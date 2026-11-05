param(
    [Parameter(Mandatory = $true)][string]$DriverDirectory,
    [Parameter(Mandatory = $true)][string]$DevconPath,
    [string]$TestCertificate,
    [switch]$Uninstall
)
$ErrorActionPreference = "Stop"
$admin = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (!$admin.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "Run this script from an elevated PowerShell."
}
if (!(Test-Path $DevconPath)) { throw "Supply the matching-architecture devcon.exe from the Windows Driver Kit." }
if ($Uninstall) {
    & $DevconPath remove "Root\AnyKVMDisplay"
    if ($LASTEXITCODE -gt 1) { throw "Driver device removal failed ($LASTEXITCODE)." }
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
$existing = @(Get-PnpDevice -Class Display -ErrorAction SilentlyContinue | Where-Object {
    $ids = Get-PnpDeviceProperty -InstanceId $_.InstanceId -KeyName DEVPKEY_Device_HardwareIds -ErrorAction SilentlyContinue
    $ids.Data -contains "Root\AnyKVMDisplay"
})
if ($existing.Count -gt 1) { throw "Multiple AnyKVM display devices exist. Remove duplicates before installing." }
$verb = if ($existing.Count) { "update" } else { "install" }
& $DevconPath $verb $infs[0].FullName "Root\AnyKVMDisplay"
if ($LASTEXITCODE -gt 1) { throw "Driver installation failed ($LASTEXITCODE). See Windows INF setupapi.dev.log." }
Write-Host "AnyKVM display driver installed. No virtual monitor is created until a client connects."
if ($LASTEXITCODE -eq 1) { Write-Host "Windows requested a restart." }
