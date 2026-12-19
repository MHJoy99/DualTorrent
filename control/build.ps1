$ErrorActionPreference = "Stop"
$proj = Join-Path $PSScriptRoot "DualTorrentControl.csproj"
$out  = Join-Path (Split-Path $PSScriptRoot -Parent) "app"

Write-Host "Publishing DualTorrent Control Panel -> $out"
dotnet publish $proj -c Release -o $out --nologo
if ($LASTEXITCODE -ne 0) { throw "dotnet publish failed ($LASTEXITCODE)" }
Write-Host "Build complete: $out\DualTorrentControl.exe"
