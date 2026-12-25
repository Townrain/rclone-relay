# Rclone Relay

[![Release](https://img.shields.io/github/v/release/Townrain/rclone-relay?style=flat-square&logo=github&color=0f66f0)](https://github.com/Townrain/rclone-relay/releases)
[![CI](https://github.com/Townrain/rclone-relay/actions/workflows/ci.yml/badge.svg)](https://github.com/Townrain/rclone-relay/actions/workflows/ci.yml)
[![rclone Sync](https://github.com/Townrain/rclone-relay/actions/workflows/sync-rclone-upstream.yml/badge.svg)](https://github.com/Townrain/rclone-relay/actions/workflows/sync-rclone-upstream.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/Townrain/rclone-relay?style=flat-square&logo=go&color=00ADD8)](go.mod)
[![Embedded rclone](https://img.shields.io/badge/rclone-v1.76.1_embedded-3B82F6?style=flat-square)](https://github.com/rclone/rclone)
[![Platform](https://img.shields.io/badge/platform-Windows_GUI_%7C_Win%2FLinux%2FmacOS_CLI-0EA5E9?style=flat-square)](#快速开始)
[![License: MIT](https://img.shields.io/github/license/Townrain/rclone-relay?style=flat-square&color=16a34a)](LICENSE)

> 单文件内置 `rclone` 的大文件加密流式分卷上传、断点续传、回读校验与零临时盘还原工具（Windows 纯原生桌面版 + 跨平台 CLI）。

## 前言

- 适合本项目的前置条件：平时自己的终端带宽小 / 不希望 24 小时开机；希望端到端加密后再上传文件；大文件因网络波动或单文件上限需要切片上传；有条件借助高带宽或长时间在线的辅助设备中转。

### 适合哪些使用场景？

- **大文件加密上云**：把几十/上百 GB 的大归档、镜像或素材包经 `rclone crypt` 端到端加密后上传，按需自动切分绕开单文件体积上限，断流后跳过已传完的分片继续传，并通过 MD5 / 回读校验兜底。
- **公用机 / 临时高带宽机器中转**：无需安装、无需外部 `rclone.exe`、无需 WinFsp 驱动；把自己的（可加密）`rclone.conf` 直接拖进窗口就能在内存中解锁使用，支持限速避免占满共享带宽，用完一键清理运行期日志与缓存，拔盘不留痕。
- **零额外磁盘空间还原**：把云端分卷直接流式拼回单个完整文件并实时核对 MD5，缺片直接拦截，不用先在本地腾出双倍空间。

---

## 核心特性

- **内置 rclone 引擎（零外部 `rclone.exe`）**：直接链接 `github.com/rclone/rclone` 与 16 个核心后端/包装层（`crypt` / `chunker` / `compress` / `combine` / `union` / `local` / `webdav` / `s3` / `sftp` / `smb` / `ftp` / `b2` / `onedrive` / `drive` / `http` / `memory`），无子进程、无本地监听端口。
- **拖拽 `rclone.conf` 自动识别 + 官方加密纯内存解锁**：
  - 支持直接将 `rclone.conf`（明文或 `RCLONE_ENCRYPT_V0` 密码加密版）**拖到 `RcloneRelay.exe` 图标上**或**拖入打开的窗口**，自动识别并纯内存加载，绝不写入 `%APPDATA%`。
  - 加密配置弹出原生遮罩密码框在内存中解锁；内置「加密导出 `rclone.conf`」按钮（兼容原版 rclone）。
  - 支持一次同时拖入 `rclone.conf` 与待上传大文件。
- **纯原生 Windows 桌面小工具**：ComCtl32 v6 现代控件、PerMonitorV2 高分屏 DPI、浅色 / Win11 深色双主题、23 处圆形 `?` 悬停/点击中文说明。
- **可靠的大文件流式引擎**：自由数字参数化分片（自描述 `.part001ofNNN` 命名，同时拦截中间缺片、尾部缺片与不同分片方案混拼）、带哈希核验的片级断点续传、MD5 / 流式回读双段校验、自动写入含整文件 `file_md5` 的本地回执、安全删源闸门、零临时盘流式还原。
- **可插拔前置网关**：彻底解耦 OpenList（`none` 直连 / `openlist` / 通用 `http`）。
- **自动化机器人持续同步最新 rclone 打包**：内置 GitHub Actions 每日巡检机器人 + Dependabot + 本地一键升级脚本。

---

## 仓库结构

```text
.
├── .github/
│   ├── dependabot.yml                 Go 依赖与 Actions 每周巡检机器人
│   └── workflows/
│       ├── ci.yml                     Push / PR 跨平台测试与编译验证
│       ├── release.yml                打 v* 标签自动编译 Win/Linux/macOS + SHA256SUMS 发布
│       └── sync-rclone-upstream.yml   每日巡检最新 rclone，自动测试、打包、提 PR 或直发 Release
├── cmd/rclone-relay/                  单文件入口（原生 GUI + 拖放启动 + CLI + Windows .syso 资源）
├── config/
│   └── rclone.conf.example            脱敏配置模板（真实 config/rclone.conf 已被 .gitignore 忽略）
├── docs/
│   └── architecture.md                架构设计与核心接口契约
├── internal/
│   ├── config/                        字节解析、Profile 预设与校验、配置发现
│   ├── engine/                        分片规划、安全闸门、流式上传、流式还原、自检、清痕
│   ├── gateway/                       可插拔前置网关接口（none / openlist / http）
│   ├── nativeui/                      纯 Go 零 CGO 原生 Win32 桌面界面
│   └── rclone/                        内置 rclone Go 引擎封装与纯内存加密配置仓库
├── profiles/                          参数预设模板（default.example.json / openlist-gateway.example.json）
├── scripts/
│   ├── build.ps1                      单元测试 + 跨平台编译 + 无密钥干净便携打包
│   ├── gen-rsrc.go                    纯 Go 生成 Windows 图标与 PerMonitorV2/ComCtl32 v6 清单
│   └── update-rclone.ps1              本地一键同步上游最新 rclone 并重新打包
├── CHANGELOG.md
├── CONTRIBUTING.md
├── LICENSE
├── Makefile
├── SECURITY.md
├── THIRD_PARTY_NOTICES.md
├── go.mod
└── go.sum
```

---

## 快速开始

### 1. 桌面版使用（Windows）

- 直接双击 `bin\RcloneRelay.exe`，或把 `rclone.conf` 与待上传的大文件直接拖到 `RcloneRelay.exe` 图标或窗口里即可使用。
- **便携随身最少文件**：
  - 直连 S3 / R2 / SFTP / WebDAV：**仅需 `RcloneRelay.exe` + 您的 `rclone.conf`（共 2 个文件）**；
  - 若经由本地 OpenList 网关中转：再将 `OpenList\` 放同级目录即可。

### 2. 本地编译与打包（需 Go 1.26+，零 CGO）

```powershell
# 运行全量单元测试与进程内加密/分块集成测试，编译并打包无密钥便携包
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1 -RunTests -PackClean

# 跨平台编译 Windows / Linux / macOS
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1 -Target all
```

### 3. CLI 命令行用法

```powershell
.\bin\rclone-relay.exe version
.\bin\rclone-relay.exe remotes -config E:\keys\rclone.conf
.\bin\rclone-relay.exe doctor
.\bin\rclone-relay.exe upload -src D:\backup\archive.tar -remote mycrypt -remote-path backups -slice-mode auto -slice-threshold 8G -slice-size 7G -bwlimit 30M -verify full
.\bin\rclone-relay.exe list -remote-dir mycrypt:backups
.\bin\rclone-relay.exe restore -remote-dir mycrypt:backups -base archive -out D:\restore\archive.tar
.\bin\rclone-relay.exe clean -dry-run
```

---

## 机器人自动更新 rclone 与打包机制

推送到 GitHub 后，内置机器人立即生效：

1. **每日上游 rclone 同步与自动打包机器人**（[.github/workflows/sync-rclone-upstream.yml](.github/workflows/sync-rclone-upstream.yml)）
   - 每天北京时间 `12:00` 自动比对 `go.mod` 与上游 `github.com/rclone/rclone@latest`；也支持在 GitHub Actions 页面手动一键运行。
   - 发现新版 rclone 时自动完成：`go get` 升级 → `go mod tidy` → `go vet` + 全量单测与加密/分块 E2E 测试 → 重新编译 Windows GUI/CLI、Linux、macOS 产物并生成 `SHA256SUMS.txt` 上传至 Artifacts。
   - **默认安全模式**：自动创建/更新 PR（`bot/update-rclone`），合并后即可发版；
   - **全自动发版模式**：在 GitHub 仓库 `Settings -> Secrets and variables -> Actions -> Variables` 新建变量 `AUTO_RELEASE_ON_RCLONE_UPDATE = true`，机器人将在测试全部通过后自动提交、打标签并直接发布带新版 `RcloneRelay.exe` 的 GitHub Release。
2. **依赖与 Actions 巡检机器人**（[.github/dependabot.yml](.github/dependabot.yml)）
   - 每周一自动巡检 Go 依赖与 GitHub Actions 安全更新。
3. **CI & Release 机器人**（[.github/workflows/ci.yml](.github/workflows/ci.yml)、[.github/workflows/release.yml](.github/workflows/release.yml)）
   - 每次 Push/PR 自动在 Windows + Linux 双平台测试；推送 `v*` 标签自动构建全平台安装包与校验和并发布 GitHub Release。
4. **本地一键同步脚本**（[scripts/update-rclone.ps1](scripts/update-rclone.ps1)）
   - 不依赖 GitHub 也能在本地随时执行 `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\update-rclone.ps1` 自动检测最新 rclone、跑完测试并产出新版便携包（兼容 Windows PowerShell 5.1 与 PowerShell 7）。

---

## 安全、合规与免责声明

- **密钥隔离**：真实密钥 `config/rclone.conf`、本机 `OpenList/`、`profiles/*.local.json` 与编译产物均已在 [.gitignore](.gitignore) 排除，**切勿提交到公开仓库**。
- **OAuth2 只读内存说明**：为确保公用机零落盘，`rclone.conf` 仅在内存中只读加载，不回写磁盘；若使用 OneDrive 等启用刷新令牌轮换（rotating refresh token）的 OAuth2 远端，退出后内存中的新令牌不会回写覆盖原文件。
- **使用合规声明**：本工具仅作为开源 [rclone](https://github.com/rclone/rclone) 协议的本地客户端封装，不包含任何账号凭据、逆向接口、破解逻辑或绕过服务商认证/防滥用机制的功能。请确保仅备份与传输您合法拥有的数据，并遵守目标云存储服务商的服务条款（ToS）、共享设备管理规范及当地法律法规。
- **第三方许可与安全披露**：本项目采用 [MIT License](LICENSE) 开源；内置编译的第三方依赖许可证与署名声明见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)，安全漏洞披露见 [SECURITY.md](SECURITY.md)，架构细节见 [docs/architecture.md](docs/architecture.md)，版本记录见 [CHANGELOG.md](CHANGELOG.md)。
