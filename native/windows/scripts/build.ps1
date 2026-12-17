$ErrorActionPreference = "Stop"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$WinDir = Split-Path -Parent $ScriptDir
$OutDir = Join-Path $WinDir "publish"

Write-Host "==> Publishing BlueLockWinHelper (.NET 8 Windows single-file)..."
dotnet publish (Join-Path $WinDir "BlueLockWinHelper.csproj") `
  -c Release `
  -r win-x64 `
  --self-contained false `
  -p:PublishSingleFile=true `
  -o $OutDir

Write-Host "==> Done: $(Join-Path $OutDir 'BlueLockWinHelper.exe')"
