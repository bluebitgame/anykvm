param(
    [Parameter(Mandatory = $true)][string]$ReleaseDirectory,
    [string]$CertificateThumbprint
)
$ErrorActionPreference = 'Stop'
$release = (Resolve-Path -LiteralPath $ReleaseDirectory).Path
$helper = Join-Path $release 'install-windows-display.ps1'
if (!(Test-Path -LiteralPath $helper)) { throw 'Build/package the Windows installer before signing it.' }
$publicPath = Join-Path $release 'drivers\AnyKVMDisplay\AnyKVMDisplay.cer'
if (!$CertificateThumbprint) {
    if (!(Test-Path -LiteralPath $publicPath)) { throw 'Supply the code-signing certificate thumbprint for a production release.' }
    $public = New-Object Security.Cryptography.X509Certificates.X509Certificate2($publicPath)
    $CertificateThumbprint = $public.Thumbprint
}
$certificates = @(foreach ($store in @('Cert:\CurrentUser\My','Cert:\LocalMachine\My')) {
    Get-ChildItem $store | Where-Object { $_.Thumbprint -eq $CertificateThumbprint -and $_.HasPrivateKey }
})
if (!$certificates.Count) { throw 'The selected signing certificate/private key is not installed on this build machine. Do not distribute the private key.' }
$result = Set-AuthenticodeSignature -LiteralPath $helper -Certificate $certificates[0] -HashAlgorithm SHA256
if ($result.Status -ne 'Valid') { throw ('Installer signing verification failed: '+$result.StatusMessage) }
Write-Output ('Signed installer helper: '+$helper)
Write-Output ('Certificate thumbprint: '+$result.SignerCertificate.Thumbprint)
