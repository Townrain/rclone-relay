# ============================================================
#  scripts/update-rclone.ps1 · 本地一键检测并同步最新 rclone 重新打包
# ============================================================
param(
    [string]$Version = '',
    [switch]$ForceBuild,
    [switch]$SkipPack
)
$ErrorActionPreference = 'Stop'

$Root = Split-Path -Parent $PSScriptRoot
Push-Location $Root
try {
    if ([string]::IsNullOrWhiteSpace($Version)) {
        $Version = '0.3.1'
        $mk = Join-Path $Root 'Makefile'
        if (Test-Path $mk) {
            $m = Select-String -Path $mk -Pattern '^VERSION\s*\?=\s*(.+)$' | Select-Object -First 1
            if ($m -and $m.Matches.Count -gt 0) {
                $Version = $m.Matches[0].Groups[1].Value.Trim()
            }
        }
    }

    Write-Host '==> 检查当前内置 rclone 与上游最新版本…' -ForegroundColor Cyan
    $current = (& go list -m -f '{{.Version}}' github.com/rclone/rclone).Trim()
    $latest  = (& go list -m -f '{{.Version}}' github.com/rclone/rclone@latest).Trim()
    if ($LASTEXITCODE -ne 0) { throw '查询上游 rclone 版本失败，请检查网络或 GOPROXY' }

    Write-Host ("  当前版本: $current")
    Write-Host ("  上游最新: $latest")

    if ($current -eq $latest -and -not $ForceBuild) {
        Write-Host '  [OK] 内置 rclone 已是最新版本，无需更新。（可加 -ForceBuild 强制重编）' -ForegroundColor Green
        return
    }

    if ($current -ne $latest) {
        Write-Host ("==> 升级 github.com/rclone/rclone $current -> $latest") -ForegroundColor Cyan
        & go get "github.com/rclone/rclone@$latest"
        if ($LASTEXITCODE -ne 0) { throw 'go get 升级 rclone 失败' }
        & go mod tidy
        if ($LASTEXITCODE -ne 0) { throw 'go mod tidy 失败' }
    }

    Write-Host '==> 运行 go vet 与全量测试…' -ForegroundColor Cyan
    & go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'go vet 失败' }

    $shellExe = if (Get-Command pwsh -ErrorAction SilentlyContinue) { 'pwsh' } else { 'powershell.exe' }
    $buildArgs = @(
        '-NoProfile', '-ExecutionPolicy', 'Bypass',
        '-File', (Join-Path $Root 'scripts\build.ps1'),
        '-Target', 'windows/amd64',
        '-Version', "$Version-rclone-$latest",
        '-RunTests'
    )
    if (-not $SkipPack) { $buildArgs += '-PackClean' }
    & $shellExe @buildArgs
    if ($LASTEXITCODE -ne 0) { throw '构建与打包失败' }

    Write-Host ("  [OK] 已完成同步打包（内置 rclone $latest）") -ForegroundColor Green
} finally {
    Pop-Location
}
