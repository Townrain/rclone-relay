# ============================================================
#  scripts/build.ps1  ·  Go 单文件构建、测试与跨平台/便携打包
# ============================================================
param(
    [ValidateSet('windows/amd64', 'linux/amd64', 'darwin/arm64', 'all')]
    [string]$Target = 'windows/amd64',
    [string]$Version = '0.3.1',
    [switch]$RunTests,
    [switch]$PackClean,
    [switch]$PackWithOpenList,
    [string]$OpenListExePath = '',
    [string]$OpenListVersion = ''
)
$ErrorActionPreference = 'Stop'

$Root = Split-Path -Parent $PSScriptRoot
$BinDir = Join-Path $Root 'bin'
$DistDir = Join-Path $Root 'dist'
New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

function Step($m) { Write-Host ('==> ' + $m) -ForegroundColor Cyan }
function Ok($m)   { Write-Host ('  [OK] ' + $m) -ForegroundColor Green }

function Populate-BaseStage([string]$StageDir) {
    New-Item -ItemType Directory -Force -Path (Join-Path $StageDir 'profiles'), (Join-Path $StageDir 'config') | Out-Null
    foreach ($exeName in @('rclone-relay.exe', 'RcloneRelay.exe')) {
        $exe = Join-Path $BinDir $exeName
        if (Test-Path $exe) { Copy-Item $exe $StageDir -Force }
    }
    Copy-Item (Join-Path $Root 'profiles\*.example.json') (Join-Path $StageDir 'profiles') -Force
    $rcEx = Join-Path $Root 'config\rclone.conf.example'
    if (Test-Path $rcEx) { Copy-Item $rcEx (Join-Path $StageDir 'config\rclone.conf.example') -Force }
    Copy-Item (Join-Path $Root 'README.md') $StageDir -Force
    foreach ($doc in @('LICENSE', 'THIRD_PARTY_NOTICES.md')) {
        $p = Join-Path $Root $doc
        if (Test-Path $p) { Copy-Item $p $StageDir -Force }
    }
}

function Get-FileSHA256Hex([string]$FilePath) {
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $fs = [System.IO.File]::OpenRead($FilePath)
    try {
        $hashBytes = $sha.ComputeHash($fs)
        return ([BitConverter]::ToString($hashBytes) -replace '-', '').ToLowerInvariant()
    } finally {
        $fs.Dispose()
        $sha.Dispose()
    }
}

function Fetch-OfficialOpenListExe([string]$DestDir, [string]$PinVersion = '') {
    $headers = @{ 'User-Agent' = 'rclone-relay-builder' }
    if ($env:GITHUB_TOKEN) {
        $headers['Authorization'] = "Bearer $($env:GITHUB_TOKEN)"
    }
    $apiUrl = 'https://api.github.com/repos/OpenListTeam/OpenList/releases/latest'
    if (-not [string]::IsNullOrWhiteSpace($PinVersion)) {
        $pinTrim = $PinVersion.Trim()
        if ($pinTrim -notmatch '^[vV]?[0-9A-Za-z._-]+$') {
            throw "无效的 OpenList 版本标签: $PinVersion"
        }
        $apiUrl = "https://api.github.com/repos/OpenListTeam/OpenList/releases/tags/$pinTrim"
        Step "从 OpenListTeam/OpenList 拉取指定版本 $pinTrim 纯净 openlist.exe…"
    } else {
        Step '从 OpenListTeam/OpenList 官方最新 Release 拉取纯净 openlist.exe…'
    }
    $rel = Invoke-RestMethod -Uri $apiUrl -Headers $headers
    $asset = $rel.assets | Where-Object { $_.name -eq 'openlist-windows-amd64.zip' } | Select-Object -First 1
    if (-not $asset) {
        $asset = $rel.assets | Where-Object { $_.name -match 'windows-amd64\.zip$' } | Select-Object -First 1
    }
    if (-not $asset) { throw '未在 OpenListTeam/OpenList Release 中找到 windows-amd64.zip 资产' }

    $tmpZip = Join-Path $DestDir $asset.name
    $tmpExt = Join-Path $DestDir '_ol_extract'
    New-Item -ItemType Directory -Force -Path $tmpExt | Out-Null
    Invoke-WebRequest -Uri $asset.browser_download_url -OutFile $tmpZip -Headers $headers -UseBasicParsing

    $actualSha = Get-FileSHA256Hex $tmpZip
    $expectedSha = ''
    if ($asset.digest -and $asset.digest -match '^sha256:([0-9a-fA-F]{64})$') {
        $expectedSha = $Matches[1].ToLowerInvariant()
    } else {
        $csAsset = $rel.assets | Where-Object { $_.name -match '(?i)(checksums|sha256).*\.txt$' } | Select-Object -First 1
        if ($csAsset) {
            $csResp = Invoke-WebRequest -Uri $csAsset.browser_download_url -Headers $headers -UseBasicParsing
            $csText = if ($csResp.Content -is [byte[]]) { [System.Text.Encoding]::UTF8.GetString($csResp.Content) } else { [string]$csResp.Content }
            foreach ($line in ($csText -split "`r?`n")) {
                if ($line -match '^\s*([0-9a-fA-F]{64})\s+\*?(.+?)\s*$' -and $Matches[2] -eq $asset.name) {
                    $expectedSha = $Matches[1].ToLowerInvariant()
                    break
                }
            }
        }
    }
    if ($expectedSha) {
        if ($actualSha -ne $expectedSha) {
            throw "OpenList 官方压缩包 SHA-256 校验失败！期望=$expectedSha 实得=$actualSha"
        }
        Ok "已通过官方 SHA-256 校验: $actualSha"
    }

    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::ExtractToDirectory($tmpZip, $tmpExt)
    $found = Get-ChildItem -Path $tmpExt -Recurse -File -Filter 'openlist.exe' | Select-Object -First 1
    if (-not $found) { throw '解压官方 OpenList 压缩包后未找到 openlist.exe' }
    Ok ("已拉取官方纯净 OpenList $($rel.tag_name) (" + [math]::Round($found.Length / 1MB, 2) + ' MB)')
    return $found.FullName
}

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
            $genPath  = Join-Path $Root 'scripts\gen-rsrc.go'
            $needSyso = (-not (Test-Path $sysoPath)) -or ((Get-Item $genPath).LastWriteTimeUtc -gt (Get-Item $sysoPath).LastWriteTimeUtc)
            if ($needSyso) {
                Step '生成/更新 Windows 应用清单 (ComCtl32 v6 / PerMonitorV2 DPI) 与图标资源 (.syso)'
                & go run $genPath -out $sysoPath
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
        try {
            Populate-BaseStage $stage
            $zip = Join-Path $DistDir ("rclone-relay-$Version-clean.zip")
            if (Test-Path $zip) { Remove-Item $zip -Force }
            Add-Type -AssemblyName System.IO.Compression.FileSystem
            [IO.Compression.ZipFile]::CreateFromDirectory($stage, $zip, [IO.Compression.CompressionLevel]::Optimal, $false)
            Ok ("干净包已生成: $zip (" + [math]::Round((Get-Item $zip).Length / 1MB, 2) + ' MB)')
        } finally {
            Remove-Item $stage -Recurse -Force -ErrorAction SilentlyContinue
        }
    }

    if ($PackWithOpenList) {
        Step '打包含纯净官方 OpenList 的一体便携发布包 (dist\)'
        New-Item -ItemType Directory -Force -Path $DistDir | Out-Null
        $stage = Join-Path $DistDir ('_stage_ol_' + [Guid]::NewGuid().ToString('N').Substring(0, 6))
        $dlTmp = Join-Path $DistDir ('_ol_dl_' + [Guid]::NewGuid().ToString('N').Substring(0, 6))
        try {
            Populate-BaseStage $stage
            $olBin = $OpenListExePath
            if ([string]::IsNullOrWhiteSpace($olBin)) {
                New-Item -ItemType Directory -Force -Path $dlTmp | Out-Null
                $olBin = Fetch-OfficialOpenListExe $dlTmp $OpenListVersion
            } elseif (-not (Test-Path $olBin -PathType Leaf)) {
                throw "指定的 OpenList 可执行文件不存在: $olBin"
            }
            # Strictly copy ONLY openlist.exe into OpenList\ — never copy any sibling data/, config, logs, or scripts.
            $olDir = Join-Path $stage 'OpenList'
            New-Item -ItemType Directory -Force -Path $olDir | Out-Null
            Copy-Item $olBin (Join-Path $olDir 'openlist.exe') -Force

            $zipOl = Join-Path $DistDir ("rclone-relay-$Version-with-openlist.zip")
            if (Test-Path $zipOl) { Remove-Item $zipOl -Force }
            Add-Type -AssemblyName System.IO.Compression.FileSystem
            [IO.Compression.ZipFile]::CreateFromDirectory($stage, $zipOl, [IO.Compression.CompressionLevel]::Optimal, $false)
            Ok ("含 OpenList 一体包已生成: $zipOl (" + [math]::Round((Get-Item $zipOl).Length / 1MB, 2) + ' MB)')
        } finally {
            Remove-Item $stage -Recurse -Force -ErrorAction SilentlyContinue
            Remove-Item $dlTmp -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
} finally {
    Pop-Location
}
