param(
    [ValidateSet("amd64", "arm64")][string]$Architecture = "amd64",
    [ValidateSet("Debug", "Release")][string]$Configuration = "Release",
    [ValidateSet("TestSign", "Off")][string]$SignMode = "TestSign"
)
$ErrorActionPreference = "Stop"
$repo = Split-Path -Parent $PSScriptRoot
$platform = if ($Architecture -eq "amd64") { "x64" } else { "ARM64" }
$output = Join-Path $repo "build\drivers\windows-$Architecture\$Configuration"
$project = Join-Path $repo "drivers\windows\AnyKVMDisplay\AnyKVMDisplay.vcxproj"
$msbuild = Get-Command MSBuild.exe -ErrorAction SilentlyContinue
if (!$msbuild) {
    $vswhere = Join-Path ${env:ProgramFiles(x86)} "Microsoft Visual Studio\Installer\vswhere.exe"
    if (Test-Path $vswhere) {
        $found = & $vswhere -latest -products * -requires Microsoft.Component.MSBuild -find "MSBuild\**\Bin\amd64\MSBuild.exe"
        if ($found) { $msbuild = Get-Item ($found | Select-Object -First 1) }
    }
}
if (!$msbuild) { throw "Install Visual Studio with C++ and WDK integration, then run from a Developer PowerShell." }
$msbuildPath = if ($msbuild.Source) { $msbuild.Source } else { $msbuild.FullName }
& $msbuildPath $project /m /t:Build "/p:Platform=$platform" "/p:Configuration=$Configuration" "/p:SignMode=$SignMode" "/p:OutDir=$output\" "/p:IntDir=$output\obj\"
if ($LASTEXITCODE -ne 0) { throw "AnyKVM display driver build failed ($LASTEXITCODE)." }
Write-Host "Driver package: $output"
Write-Host "The application build remains separate: python tools/build.py --targets windows/$Architecture"
Write-Host "See docs/windows-virtual-display.md for certificate trust, installation and interactive tests."
