# ============================================================
#  scripts/build.ps1  ·  Go 单文件构建、测试与跨平台/便携打包
# ============================================================
param(
    [ValidateSet('windows/amd64', 'linux/amd64', 'darwin/arm64', 'all')]
    [string]$Target = 'windows/amd64',
    [string]$Version = '0.2.0',
    [switch]$RunTests,
    [switch]$PackClean
)
$ErrorActionPreference = 'Stop'

$Root = Split-Path -Parent $PSScriptRoot
$BinDir = Join-Path $Root 'bin'
$DistDir = Join-Path $Root 'dist'
New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

function Step($m) { Write-Host ('==> ' + $m) -ForegroundColor Cyan }
function Ok($m)   { Write-Host ('  [OK] ' + $m) -ForegroundColor Green }

Push-Location $Root
try {
    if ($RunTests) {
        Step '运行 Go 全量单元测试与集成测试'
        & go test -v ./...
        if ($LASTEXITCODE -ne 0) { throw 'go test 失败' }
        Ok 'go test 全部通过'
    }

    $targets = if ($Target -eq 'all') { @('windows/amd64', 'linux/amd64', 'darwin/arm64') } else { @($Target) }
    foreach ($t in $targets) {
        $parts = $t -split '/'
        $goos = $parts[0]; $goarch = $parts[1]
        $ext = if ($goos -eq 'windows') { '.exe' } else { '' }
        $outName = if ($Target -eq 'all') { "rclone-relay-$goos-$goarch$ext" } else { "rclone-relay$ext" }
        $outPath = Join-Path $BinDir $outName

        if ($goos -eq 'windows' -and $goarch -eq 'amd64') {
            $sysoPath = Join-Path $Root 'cmd\rclone-relay\rsrc_windows_amd64.syso'
            if (-not (Test-Path $sysoPath)) {
                Step '生成 Windows 应用清单 (ComCtl32 v6 / PerMonitorV2 DPI) 与图标资源 (.syso)'
                & go run (Join-Path $Root 'scripts\gen-rsrc.go') -out $sysoPath
                if ($LASTEXITCODE -ne 0) { throw '生成 .syso 资源失败' }
            }
        }

        Step ("编译 $t -> $outPath")
        $env:GOOS = $goos
        $env:GOARCH = $goarch
        $env:CGO_ENABLED = '0'
        & go build -trimpath -ldflags "-s -w -X main.Version=$Version" -o $outPath ./cmd/rclone-relay
        if ($LASTEXITCODE -ne 0) { throw "编译 $t 失败" }
        Ok ("产出 CLI: $outPath (" + [math]::Round((Get-Item $outPath).Length / 1MB, 2) + ' MB)')

        if ($goos -eq 'windows') {
            $guiPath = Join-Path $BinDir 'RcloneRelay.exe'
            Step ("编译 Windows 无黑窗独立桌面版 -> $guiPath")
            & go build -trimpath -ldflags "-s -w -H=windowsgui -X main.Version=$Version" -o $guiPath ./cmd/rclone-relay
            if ($LASTEXITCODE -ne 0) { throw "编译 RcloneRelay.exe 失败" }
            Ok ("产出桌面版: $guiPath (" + [math]::Round((Get-Item $guiPath).Length / 1MB, 2) + ' MB)')
        }
    }
    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue

    if ($PackClean) {
        Step '打包无密钥干净便携发布包 (dist\)'
        New-Item -ItemType Directory -Force -Path $DistDir | Out-Null
        $stage = Join-Path $DistDir ('_stage_' + [Guid]::NewGuid().ToString('N').Substring(0, 6))
        New-Item -ItemType Directory -Force -Path (Join-Path $stage 'profiles'), (Join-Path $stage 'config') | Out-Null
        try {
            foreach ($exeName in @('rclone-relay.exe', 'RcloneRelay.exe')) {
                $exe = Join-Path $BinDir $exeName
                if (Test-Path $exe) { Copy-Item $exe $stage -Force }
            }
            Copy-Item (Join-Path $Root 'profiles\*.example.json') (Join-Path $stage 'profiles') -Force
            $rcEx = Join-Path $Root 'config\rclone.conf.example'
            if (Test-Path $rcEx) { Copy-Item $rcEx (Join-Path $stage 'config\rclone.conf.example') -Force }
            Copy-Item (Join-Path $Root 'README.md') $stage -Force
            $lic = Join-Path $Root 'LICENSE'
            if (Test-Path $lic) { Copy-Item $lic $stage -Force }
            $tpn = Join-Path $Root 'THIRD_PARTY_NOTICES.md'
            if (Test-Path $tpn) { Copy-Item $tpn $stage -Force }

            $zip = Join-Path $DistDir ("rclone-relay-$Version-clean.zip")
            if (Test-Path $zip) { Remove-Item $zip -Force }
            Add-Type -AssemblyName System.IO.Compression.FileSystem
            [IO.Compression.ZipFile]::CreateFromDirectory($stage, $zip, [IO.Compression.CompressionLevel]::Optimal, $false)
            Ok ("干净包已生成: $zip (" + [math]::Round((Get-Item $zip).Length / 1MB, 2) + ' MB)')
        } finally {
            Remove-Item $stage -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
} finally {
    Pop-Location
}
