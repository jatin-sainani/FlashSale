$ErrorActionPreference = "Stop"

$root = Split-Path -Parent $PSScriptRoot
$src = Join-Path $root "src"
$outDir = $PSScriptRoot
$bootstrap = Join-Path $outDir "bootstrap"
$zipFile = Join-Path $outDir "bootstrap.zip"

Push-Location $src
try {
    go mod tidy
    $env:GOOS = "linux"
    $env:GOARCH = "amd64"
    $env:CGO_ENABLED = "0"
    go build -o $bootstrap .
}
finally {
    Pop-Location
}

if (Test-Path $zipFile) {
    Remove-Item $zipFile -Force
}

Compress-Archive -Path $bootstrap -DestinationPath $zipFile
Remove-Item $bootstrap -Force

Write-Host "Created $zipFile"
