param(
    [Parameter(Mandatory = $true)][string]$DriverDirectory,
    [string]$DevconPath,
    [string]$TestCertificate,
    [switch]$Uninstall,
    [switch]$PassThru
)
$ErrorActionPreference = "Stop"
$admin = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (!$admin.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "Run this script from an elevated PowerShell."
}
if ($DevconPath -and !(Test-Path -LiteralPath $DevconPath)) { throw "The supplied DevCon executable does not exist." }
function Invoke-DisplayPnP([string[]]$Arguments) {
    $ErrorActionPreference = 'Continue'
    & "$env:SystemRoot\System32\pnputil.exe" @Arguments 2>&1 | ForEach-Object { Write-Host $_ }
    return $LASTEXITCODE
}
$existing = @(Get-PnpDevice -ErrorAction SilentlyContinue | Where-Object {
    $_.InstanceId -like 'ROOT\DISPLAY\*' -or $_.FriendlyName -eq 'AnyKVM Virtual Display'
} | Where-Object {
    $ids = Get-PnpDeviceProperty -InstanceId $_.InstanceId -KeyName DEVPKEY_Device_HardwareIds -ErrorAction SilentlyContinue
    $ids.Data -contains "Root\AnyKVMDisplay"
})
if ($existing.Count -gt 1) { throw "Multiple AnyKVM display devices exist. Remove duplicates before installing." }
if ($Uninstall) {
    if ($DevconPath) {
        & $DevconPath remove "Root\AnyKVMDisplay"
        if ($LASTEXITCODE -gt 1) { throw "Driver device removal failed ($LASTEXITCODE)." }
    } elseif ($existing.Count) {
        $result = Invoke-DisplayPnP -Arguments @('/remove-device', $existing[0].InstanceId)
        if ($result -ne 0 -and $result -ne 3010) { throw "Driver device removal failed ($result)." }
    }
    Write-Host "Device removed. The package remains in the Driver Store."
    return
}
$infs = @(Get-ChildItem $DriverDirectory -Filter AnyKVMDisplay.inf -Recurse | Where-Object {
    (Test-Path (Join-Path $_.DirectoryName "AnyKVMDisplay.cat")) -and
    (Test-Path (Join-Path $_.DirectoryName "AnyKVMDisplay.dll"))
})
if ($infs.Count -ne 1) { throw "DriverDirectory must contain exactly one complete INF/CAT/DLL package; point it at the WDK package folder." }
if ($TestCertificate) {
    # Trust is explicit; this script never changes Secure Boot or boot settings.
    Import-Certificate -FilePath $TestCertificate -CertStoreLocation Cert:\LocalMachine\Root | Out-Null
    Import-Certificate -FilePath $TestCertificate -CertStoreLocation Cert:\LocalMachine\TrustedPublisher | Out-Null
}
if ($DevconPath) {
    $verb = if ($existing.Count) { "update" } else { "install" }
    & $DevconPath $verb $infs[0].FullName "Root\AnyKVMDisplay"
    if ($LASTEXITCODE -gt 1) { throw "Driver installation failed ($LASTEXITCODE). See Windows INF setupapi.dev.log." }
    $restart = $LASTEXITCODE -eq 1
} else {
    # SetupAPI creates the root device; PnPUtil alone only stages its package.
    if (!$existing.Count) {
        Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;
public static class AnyKVMRootDisplay {
    [StructLayout(LayoutKind.Sequential)] struct DeviceInfo {
        public uint Size; public Guid ClassGuid; public uint DevInst; public UIntPtr Reserved;
    }
    [DllImport("setupapi.dll",SetLastError=true)] static extern IntPtr SetupDiCreateDeviceInfoList(ref Guid guid,IntPtr parent);
    [DllImport("setupapi.dll",CharSet=CharSet.Unicode,SetLastError=true)] static extern bool SetupDiCreateDeviceInfo(IntPtr set,string name,ref Guid guid,string description,IntPtr parent,uint flags,ref DeviceInfo info);
    [DllImport("setupapi.dll",CharSet=CharSet.Unicode,SetLastError=true)] static extern bool SetupDiSetDeviceRegistryProperty(IntPtr set,ref DeviceInfo info,uint property,byte[] value,uint size);
    [DllImport("setupapi.dll",SetLastError=true)] static extern bool SetupDiCallClassInstaller(uint function,IntPtr set,ref DeviceInfo info);
    [DllImport("setupapi.dll",CharSet=CharSet.Unicode,SetLastError=true)] static extern bool SetupDiGetDeviceInstanceId(IntPtr set,ref DeviceInfo info,StringBuilder id,uint size,out uint required);
    [DllImport("setupapi.dll")] static extern bool SetupDiDestroyDeviceInfoList(IntPtr set);
    static void Check(bool ok) { if(!ok) throw new Win32Exception(Marshal.GetLastWin32Error()); }
    public static string Create() {
        Guid guid=new Guid("4d36e968-e325-11ce-bfc1-08002be10318");
        IntPtr set=SetupDiCreateDeviceInfoList(ref guid,IntPtr.Zero);
        if(set==new IntPtr(-1)) throw new Win32Exception(Marshal.GetLastWin32Error());
        var info=new DeviceInfo {Size=(uint)Marshal.SizeOf(typeof(DeviceInfo))};
        bool registered=false;
        try {
            Check(SetupDiCreateDeviceInfo(set,"Display",ref guid,"AnyKVM Virtual Display",IntPtr.Zero,1,ref info));
            byte[] ids=Encoding.Unicode.GetBytes("Root\\AnyKVMDisplay\0\0");
            Check(SetupDiSetDeviceRegistryProperty(set,ref info,1,ids,(uint)ids.Length));
            Check(SetupDiCallClassInstaller(0x19,set,ref info)); registered=true;
            var id=new StringBuilder(512); uint required;
            Check(SetupDiGetDeviceInstanceId(set,ref info,id,(uint)id.Capacity,out required));
            registered=false; return id.ToString();
        } finally {
            if(registered) SetupDiCallClassInstaller(5,set,ref info);
            SetupDiDestroyDeviceInfoList(set);
        }
    }
}
'@
        $created = [AnyKVMRootDisplay]::Create()
    }
    try {
        $result = Invoke-DisplayPnP -Arguments @('/add-driver', $infs[0].FullName, '/install')
        if ($result -ne 0 -and $result -ne 3010) { throw "Driver installation failed ($result). See Windows INF setupapi.dev.log." }
        $restart = $result -eq 3010
        $instance = if ($created) { $created } else { $existing[0].InstanceId }
        $problem = (Get-PnpDeviceProperty -InstanceId $instance -KeyName DEVPKEY_Device_ProblemCode).Data
        if ($problem -eq 14) { $restart = $true }
        elseif ($problem -ne 0) { throw "AnyKVM display device has problem code $problem. Check device and Code Integrity logs." }
    } catch {
        if ($created) { [void](Invoke-DisplayPnP -Arguments @('/remove-device', $created)) }
        throw
    }
}
Write-Host "AnyKVM display driver installed. No virtual monitor is created until a client connects."
if ($restart) { Write-Host "Windows requested a restart. Restart manually before using screen:virtual." }
if ($PassThru) { [pscustomobject]@{ RestartRequired = [bool]$restart } }
