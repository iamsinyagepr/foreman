# Builds the Windows downloads into dist/ for a release:
#   dist/foreman-windows-amd64.exe   (most PCs)
#   dist/foreman-windows-arm64.exe   (Windows on ARM)
#   dist/SHA256SUMS.txt
# Both carry the icon (rsrc_windows_*.syso). Upload them to a GitHub release;
# the site's download buttons point at the latest release's amd64 file.
#
#   powershell -ExecutionPolicy Bypass -File scripts\release.ps1 -Version 0.2.2
#
# -Version must match appVersion in update.go: that's what the app reports
# and compares against the latest release when it checks for updates.
param([string]$Version = '')
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
Push-Location $root
try {
  $m = Select-String -Path update.go -Pattern 'var appVersion = "([^"]+)"'
  if (-not $m) { throw "appVersion not found in update.go" }
  $appVersion = $m.Matches[0].Groups[1].Value
  if ($Version -and $Version.TrimStart('v') -ne $appVersion) {
    throw "update.go says $appVersion but you're releasing ${Version}: bump appVersion first"
  }
  "foreman v$appVersion"
  go test ./...
  if ($LASTEXITCODE -ne 0) { throw "tests failed" }
  New-Item -ItemType Directory -Force dist | Out-Null
  $env:CGO_ENABLED = '0'
  $env:GOOS = 'windows'
  foreach ($arch in 'amd64', 'arm64') {
    $env:GOARCH = $arch
    $out = "dist\foreman-windows-$arch.exe"
    go build -trimpath -ldflags="-s -w" -o $out .
    if ($LASTEXITCODE -ne 0) { throw "build failed for $arch" }
    "built $out"
  }
  Get-ChildItem dist\foreman-windows-*.exe | ForEach-Object { "{0}  {1}" -f (Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower(), $_.Name } |
    Set-Content -Encoding ascii dist\SHA256SUMS.txt
  Get-Content dist\SHA256SUMS.txt
} finally {
  Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
  Pop-Location
}
