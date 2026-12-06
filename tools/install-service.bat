@echo off
setlocal DisableDelayedExpansion
set "ANYKVM_INSTALLER_SELF=%~f0"
set "INSTALL_POWERSHELL=%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe"
if exist "%SystemRoot%\Sysnative\WindowsPowerShell\v1.0\powershell.exe" set "INSTALL_POWERSHELL=%SystemRoot%\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
"%INSTALL_POWERSHELL%" -NoProfile -ExecutionPolicy Bypass -Command "$text=[IO.File]::ReadAllText($env:ANYKVM_INSTALLER_SELF); & ([scriptblock]::Create(($text -split '# POWERSHELL_PAYLOAD\r?\n',2)[1]))"
set "INSTALL_RESULT=%ERRORLEVEL%"
echo.
if "%INSTALL_RESULT%"=="3010" echo Installation completed. Restart Windows before using the virtual display.
if not "%INSTALL_RESULT%"=="0" if not "%INSTALL_RESULT%"=="3010" echo Installation failed. See the message above.
pause
exit /b %INSTALL_RESULT%
# POWERSHELL_PAYLOAD
$ErrorActionPreference = 'Stop'
try {
    $self = $env:ANYKVM_INSTALLER_SELF
    $source = Split-Path -Parent $self
    if (!(Test-Path -LiteralPath (Join-Path $source 'anykvm.exe'))) {
        throw 'Place install-service.bat beside anykvm.exe in the extracted release folder.'
    }
    $driver = Join-Path $source 'drivers\AnyKVMDisplay'
    $driverHelper = Join-Path $source 'install-windows-display.ps1'
    $hasDriver = Test-Path -LiteralPath $driver
    $certificate = Join-Path $driver 'AnyKVMDisplay.cer'
    if ($hasDriver) {
        foreach ($file in @('AnyKVMDisplay.inf','AnyKVMDisplay.cat','AnyKVMDisplay.dll')) {
            if (!(Test-Path -LiteralPath (Join-Path $driver $file))) { throw "Incomplete virtual display package: missing $file." }
        }
        if (!(Test-Path -LiteralPath $driverHelper)) { throw 'The release is missing install-windows-display.ps1.' }
        if (Test-Path -LiteralPath $certificate) {
            $cert = New-Object Security.Cryptography.X509Certificates.X509Certificate2($certificate)
            $signer = (Get-AuthenticodeSignature (Join-Path $driver 'AnyKVMDisplay.cat')).SignerCertificate
            if (!$signer -or $signer.Thumbprint -ne $cert.Thumbprint) { throw 'Bundled test certificate does not match the signed driver catalog.' }
            $trustedRoot = Test-Path ('Cert:\LocalMachine\Root\'+$cert.Thumbprint)
            $trustedPublisher = Test-Path ('Cert:\LocalMachine\TrustedPublisher\'+$cert.Thumbprint)
            if ((!$trustedRoot -or !$trustedPublisher) -and $env:ANYKVM_TRUST_BUNDLED_TEST_CERT -ne '1') {
                Write-Host 'The bundled display driver uses a development test certificate.'
                Write-Host ('Certificate: '+$cert.Subject+'; thumbprint: '+$cert.Thumbprint)
                Write-Host 'Installing it will trust this certificate in the machine Root and TrustedPublisher stores.'
                if ((Read-Host 'Type YES to trust this certificate and install the driver') -cne 'YES') { throw 'Test certificate trust was not approved. No installation was performed.' }
                $env:ANYKVM_TRUST_BUNDLED_TEST_CERT = '1'
            }
        }
    }
    $principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    if (!$principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        $safeSelf = $self.Replace("'", "''")
        $command = '$env:ANYKVM_INSTALLER_SELF = ''__SELF__''; $env:ANYKVM_TRUST_BUNDLED_TEST_CERT = ''__TRUST__''; $text=[IO.File]::ReadAllText($env:ANYKVM_INSTALLER_SELF); & ([scriptblock]::Create(($text -split ''# POWERSHELL_PAYLOAD\r?\n'',2)[1]))'
        $trust = if ($env:ANYKVM_TRUST_BUNDLED_TEST_CERT -eq '1') { '1' } else { '0' }
        $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($command.Replace('__SELF__', $safeSelf).Replace('__TRUST__',$trust)))
        $child = Start-Process (Join-Path $PSHOME 'powershell.exe') -Verb RunAs -WindowStyle Hidden -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-EncodedCommand',$encoded) -Wait -PassThru
        if ($child.ExitCode -ne 0 -and $child.ExitCode -ne 3010) { throw "Administrator installation failed (exit $($child.ExitCode)). Check %ProgramData%\AnyKVM\logs\install-service.log." }
        if ($child.ExitCode -eq 3010) { Write-Host 'Restart Windows before using the virtual display.' -ForegroundColor Yellow }
        Write-Host 'AnyKVM service installed and started.'
        if ($hasDriver) { Write-Host 'Bundled virtual display driver installation completed. Check the install log for any restart requirement.' }
        Write-Host 'Default local settings: http://127.0.0.1:8080/settings/ (unless an existing configuration uses another address).'
        exit 0
    }

    $destination = Join-Path $env:ProgramFiles 'AnyKVM'
    $data = Join-Path $env:ProgramData 'AnyKVM'
    $exe = Join-Path $destination 'anykvm.exe'
    $config = Join-Path $data 'config.yaml'
    $service = Get-Service AnyKVM -ErrorAction SilentlyContinue
    if ($service) {
        $startup = (Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Services\AnyKVM' -Name AnyKVMStartup).AnyKVMStartup | ConvertFrom-Json
        if (![string]::Equals($startup.Executable,$exe,[StringComparison]::OrdinalIgnoreCase)) {
            throw 'Existing AnyKVM uses another installation directory. Update it using its existing deployment procedure.'
        }
        $config = $startup.Config
        if (!(Test-Path -LiteralPath $config)) { throw 'The existing service configuration is missing; restore it before reinstalling.' }
    }
    New-Item -ItemType Directory -Path $destination,$data -Force | Out-Null
    & icacls.exe $data /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' | Out-Null
    if ($LASTEXITCODE) { throw 'Cannot protect service configuration storage.' }
    New-Item -ItemType Directory -Path (Join-Path $data 'logs') -Force | Out-Null
    Start-Transcript -Path (Join-Path $data 'logs\install-service.log') -Force | Out-Null
    $restartRequired = $false
    try {
        if ($service -and $service.Status -ne 'Stopped') {
            Stop-Service AnyKVM
            $service.WaitForStatus('Stopped',[TimeSpan]::FromSeconds(35))
        }
        if ($hasDriver) {
            # Trust must be established before loading the signed .ps1 helper.
            # Importing only inside that helper is too late under AllSigned.
            if (Test-Path -LiteralPath $certificate) {
                Import-Certificate -FilePath $certificate -CertStoreLocation Cert:\LocalMachine\Root | Out-Null
                Import-Certificate -FilePath $certificate -CertStoreLocation Cert:\LocalMachine\TrustedPublisher | Out-Null
            }
            $helperSignature = Get-AuthenticodeSignature -LiteralPath $driverHelper
            if ($helperSignature.Status -ne 'Valid') { throw ('Driver installation helper signature is not trusted: '+$helperSignature.Status+'. Obtain the signed installer helper from the release package.') }
            if ((Test-Path -LiteralPath $certificate) -and $helperSignature.SignerCertificate.Thumbprint -ne $cert.Thumbprint) { throw 'Installer helper and bundled driver certificate do not match.' }
            $driverArguments = @{ DriverDirectory = $driver }
            $driverResult = & $driverHelper @driverArguments -PassThru
            $restartRequired = [bool]$driverResult.RestartRequired
        }
        if (![string]::Equals([IO.Path]::GetFullPath($source),[IO.Path]::GetFullPath($destination),[StringComparison]::OrdinalIgnoreCase)) {
            Copy-Item -LiteralPath (Join-Path $source 'anykvm.exe') -Destination $exe -Force
            $launcher = Join-Path $source 'launcher.exe'
            if (Test-Path -LiteralPath $launcher) { Copy-Item -LiteralPath $launcher -Destination $destination -Force }
            Get-ChildItem -LiteralPath $source -Filter '*.dll' -File | ForEach-Object { Copy-Item -LiteralPath $_.FullName -Destination $destination -Force }
            foreach ($name in @('lib','runtime','licenses')) {
                $directory = Join-Path $source $name
                if (Test-Path -LiteralPath $directory) { Copy-Item -LiteralPath $directory -Destination $destination -Recurse -Force }
            }
        }
        if (!(Test-Path -LiteralPath $config)) {
            $seed = Join-Path $source 'config.yaml'
            if (Test-Path -LiteralPath $seed) {
                Copy-Item -LiteralPath $seed -Destination $config
            } else {
                $default = @'
web:
  http: "127.0.0.1:8080"
targets:
  - name: Local desktop
    video:
      source: screen:0
    hid:
      device: local
    audio:
      source: auto
'@
                if ($hasDriver) {
                    $default = $default.Replace('name: Local desktop','name: Virtual desktop').Replace('source: screen:0',"source: screen:virtual`r`n      mode: '@30'")
                }
                [IO.File]::WriteAllText($config,$default,(New-Object Text.UTF8Encoding($false)))
            }
        }
        Push-Location $data
        try {
            & $exe -service install -config $config -info
            if ($LASTEXITCODE) { throw "Service installation failed (exit $LASTEXITCODE)." }
            & $exe -service status
            if ($LASTEXITCODE) { throw 'Service status check failed.' }
            (Get-Service AnyKVM).WaitForStatus('Running',[TimeSpan]::FromSeconds(35))
            Write-Host "Installed executable: $exe"
            Write-Host "Configuration: $config"
            Write-Host "Service log: $data\logs\service.log"
        } finally { Pop-Location }
    } finally {
        if ($service -and (Get-Service AnyKVM).Status -eq 'Stopped') { Start-Service AnyKVM -ErrorAction Continue }
        Stop-Transcript | Out-Null
    }
    if ($restartRequired) { exit 3010 }
    exit 0
} catch {
    Write-Host $_.Exception.Message -ForegroundColor Red
    exit 1
}
