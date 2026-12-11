$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false

$installer = (Resolve-Path "dist/studio-windows-amd64/inferyard-studio-v$($env:VERSION)-windows-amd64.exe").Path
$install = Join-Path $env:RUNNER_TEMP 'inferyard-studio-install'
$result = Start-Process -FilePath $installer -ArgumentList @(
  '/SP-', '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', "/DIR=`"$install`""
) -Wait -PassThru
if ($result.ExitCode -ne 0) { throw "Installer exit code: $($result.ExitCode)" }

$binary = Join-Path $install 'inferyard-studio.exe'
if (-not (Test-Path -LiteralPath $binary -PathType Leaf)) { throw 'Installed executable is missing' }
& $binary --help *> $null
if ($LASTEXITCODE -ne 0) { throw "Installed --help exit code: $LASTEXITCODE" }
& $binary --debug-ui *> $null
if ($LASTEXITCODE -ne 2) { throw "Installed --debug-ui exit code: $LASTEXITCODE" }

$uninstaller = Join-Path $install 'unins000.exe'
if (-not (Test-Path -LiteralPath $uninstaller -PathType Leaf)) { throw 'Uninstaller is missing' }
$result = Start-Process -FilePath $uninstaller -ArgumentList @(
  '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART'
) -Wait -PassThru
if ($result.ExitCode -ne 0) { throw "Uninstaller exit code: $($result.ExitCode)" }

$deadline = [DateTime]::UtcNow.AddSeconds(30)
while ((Test-Path -LiteralPath $install) -and ([DateTime]::UtcNow -lt $deadline)) {
  Start-Sleep -Milliseconds 100
}
if (Test-Path -LiteralPath $install) { throw 'Uninstall did not remove the application directory within 30 seconds' }
exit 0
