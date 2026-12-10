# The same script can be run from a file or from an elevated interactive shell.
$ErrorActionPreference = 'Stop'
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this installer in PowerShell as Administrator.'
}

$machine = $env:PROCESSOR_ARCHITEW6432
if (-not $machine) { $machine = $env:PROCESSOR_ARCHITECTURE }
$architecture = switch ($machine) {
    'AMD64' { 'amd64' }
    'ARM64' { 'arm64' }
    default { throw "No release build for Windows/$machine." }
}
$release = 'https://github.com/matveynator/chicha-isotope-map/releases/download/stable-release'
$asset = "chicha-isotope-map_windows_${architecture}.exe"
$workdir = Join-Path ([System.IO.Path]::GetTempPath()) ('chicha-install-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $workdir | Out-Null
try {
    $manifest = Join-Path $workdir 'SHA256SUMS'
    $binary = Join-Path $workdir $asset
    Invoke-WebRequest -UseBasicParsing -Uri "$release/SHA256SUMS" -OutFile $manifest
    $pattern = '^([0-9a-f]{64})\s+' + [regex]::Escape($asset) + '$'
    $checksums = @(Select-String -LiteralPath $manifest -Pattern $pattern)
    if ($checksums.Count -ne 1) { throw "This release does not contain Windows/$architecture." }
    Invoke-WebRequest -UseBasicParsing -Uri "$release/$asset" -OutFile $binary
    $actual = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash
    if ($actual -ne $checksums[0].Matches[0].Groups[1].Value) {
        throw "SHA-256 verification failed for $asset."
    }
    if ($args.Count -gt 0 -and $args[0] -in @('--uninstall', '-uninstall')) {
        & $binary @args
    } else {
        & $binary --install @args
    }
    if ($LASTEXITCODE -ne 0) { throw "Chicha Isotope Map exited with status $LASTEXITCODE." }
} finally {
    Remove-Item -LiteralPath $workdir -Recurse -Force
}
