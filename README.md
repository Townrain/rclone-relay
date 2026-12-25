# Rclone Relay

[![Release](https://img.shields.io/github/v/release/Townrain/rclone-relay?style=flat-square&logo=github&color=0f66f0)](https://github.com/Townrain/rclone-relay/releases)
[![CI](https://github.com/Townrain/rclone-relay/actions/workflows/ci.yml/badge.svg)](https://github.com/Townrain/rclone-relay/actions/workflows/ci.yml)
[![rclone Sync](https://github.com/Townrain/rclone-relay/actions/workflows/sync-rclone-upstream.yml/badge.svg)](https://github.com/Townrain/rclone-relay/actions/workflows/sync-rclone-upstream.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/Townrain/rclone-relay?style=flat-square&logo=go&color=00ADD8)](go.mod)
[![Embedded rclone](https://img.shields.io/badge/rclone-v1.76.1_embedded-3B82F6?style=flat-square)](https://github.com/rclone/rclone)
[![Platform](https://img.shields.io/badge/platform-Windows_GUI_%7C_Win%2FLinux%2FmacOS_CLI-0EA5E9?style=flat-square)](#快速开始)
[![License: AGPL-3.0](https://img.shields.io/github/license/Townrain/rclone-relay?style=flat-square&color=16a34a)](LICENSE)

> 单文件内置 `rclone` 的大文件加密流式分卷上传、断点续传、回读校验与零临时盘还原工具（Windows 纯原生桌面版 + 跨平台 CLI）。

## 前言

- 适合本项目的前置条件：平时自己的终端带宽小 / 不希望 24 小时开机；希望端到端加密后再上传文件；大文件因网络波动或单文件上限需要切片上传；有条件借助高带宽或长时间在线的辅助设备中转。

### 适合哪些使用场景？

- **大文件加密上云**：把几十/上百 GB 的大归档、镜像或素材包经 `rclone crypt` 端到端加密后上传，按需自动切分绕开单文件体积上限，断流后跳过已传完的分片继续传，并通过 MD5 / 回读校验兜底。
- **公用机 / 临时高带宽机器中转**：无需安装、无需外部 `rclone.exe`、无需 WinFsp 驱动；把自己的（可加密）`rclone.conf` 直接拖进窗口就能在内存中解锁使用，支持限速避免占满共享带宽，用完一键清理运行期日志与缓存，拔盘不留痕。
- **零额外磁盘空间还原与自愈**：把云端分卷直接流式拼回单个完整文件并实时核对 MD5 / SHA-256，缺片直接拦截；若上传时开启了可选 Reed-Solomon 纠删冗余，哪怕云端丢失或静默损坏最多 `P` 个分片也能零临时盘无损自愈。

### 不适用哪些场景？

- **常规海量小文件目录增量备份**（如照片库、代码仓库、NAS Docker 卷）：请直接使用成熟的 **Restic + Backrest / Pluton**，无需引入本工具。本工具专门面向「数十至数百 GiB 单体大文件 + 弱一致/限速网盘 + 公用机零痕」场景。

---

## 核心特性

- **内置 rclone 引擎（零外部 `rclone.exe`）**：直接链接 `github.com/rclone/rclone` 与 16 个核心后端/包装层（`crypt` / `chunker` / `compress` / `combine` / `union` / `local` / `webdav` / `s3` / `sftp` / `smb` / `ftp` / `b2` / `onedrive` / `drive` / `http` / `memory`），无子进程、无本地监听端口。
- **拖拽 `rclone.conf` 自动识别 + 官方加密纯内存解锁**：
  - 支持直接将 `rclone.conf`（明文或 `RCLONE_ENCRYPT_V0` 密码加密版）**拖到 `RcloneRelay.exe` 图标上**或**拖入打开的窗口**，自动识别并纯内存加载，绝不写入 `%APPDATA%`。
  - 加密配置弹出原生遮罩密码框在内存中解锁；内置「加密导出 `rclone.conf`」按钮（兼容原版 rclone）。
  - 支持一次同时拖入 `rclone.conf` 与待上传大文件。
- **纯原生 Windows 桌面小工具**：ComCtl32 v6 现代控件、PerMonitorV2 高分屏 DPI、浅色 / Win11 深色双主题、23 处圆形 `?` 悬停/点击中文说明。
- **可靠的大文件流式引擎**：
  - 自由数字参数化粗分片（自描述 `.part001ofNNN` 命名，同时拦截中间缺片、尾部缺片与分片方案冲突）；
  - 单遍流式双算 **MD5 + SHA-256**，生成本地回执与约 2 KB 远端明文清单（`.relay.json`），支持跨机哈希核验断点续传；
  - 四档校验：**完整校验** / **Range 抽检校验**（首尾 + 随机区间共约 4 MiB，专为限流网盘省 99.9% 下行流量）/ **快速单对象探测**（绕过 OpenList 目录缓存）/ 不校验；
  - **可选系统码 Reed-Solomon 纠删冗余自愈**（纯 Go 零临时盘、数据分片保持 100% 原样零锁定，容忍云端丢失或静默损坏最多 `P` 个分片并自动无损重建）；
  - 安全删源闸门与零临时盘流式还原。
- **可插拔前置网关**：彻底解耦 OpenList（`none` 直连 / `openlist` / 通用 `http`）。
- **持续跟进上游 rclone**：每日自动检测上游新版本，Release 均由 CI 自动构建并附带 `SHA256SUMS.txt` 校验和。

---

## 仓库结构

```text
.
├── .github/                           CI / Release / 上游 rclone 同步工作流与 Issue 模板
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

- 从 [Releases](https://github.com/Townrain/rclone-relay/releases) 按需选择下载：
  - **标准精简便携版**（`rclone-relay-*-windows-amd64-portable.zip` 或单文件 `RcloneRelay-*.exe`）：适合直连 S3 / R2 / SFTP / WebDAV 等远端，仅需 `RcloneRelay.exe` + 您的 `rclone.conf`；
  - **含 OpenList 一体便携版**（`rclone-relay-*-windows-amd64-with-openlist.zip`）：已内置纯净官方 `OpenList\openlist.exe`（零账号数据），解压后双击 `RcloneRelay.exe` 即可一键点击「启动网关」使用（首次启动 OpenList 可在 `OpenList\` 目录运行 `openlist.exe admin set <密码>` 初始化管理密码）。
- 支持把 `rclone.conf` 与待上传的大文件直接拖到 `RcloneRelay.exe` 图标或打开的窗口里自动识别。

### 2. 本地编译与打包（需 Go 1.26+，零 CGO）

```powershell
# 运行全量单元测试与进程内加密/分块集成测试，编译并打包无密钥便携包
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1 -RunTests -PackClean

# 额外打包「含纯净官方 OpenList」的一体便携包（自动从上游 Release 拉取 openlist.exe）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1 -PackClean -PackWithOpenList

# 跨平台编译 Windows / Linux / macOS
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1 -Target all
```

### 3. CLI 命令行用法

```powershell
.\bin\rclone-relay.exe version
.\bin\rclone-relay.exe remotes -config E:\keys\rclone.conf
.\bin\rclone-relay.exe doctor
.\bin\rclone-relay.exe upload -src D:\backup\archive.tar -remote mycrypt -remote-path backups -slice-mode auto -slice-threshold 8G -slice-size 7G -parity 1 -bwlimit 30M -verify sample
.\bin\rclone-relay.exe list -remote-dir mycrypt:backups
.\bin\rclone-relay.exe restore -remote-dir mycrypt:backups -base archive.tar -out D:\restore\archive.tar
.\bin\rclone-relay.exe clean -dry-run
```

### 4. 零格式锁定：脱离本工具的独立应急恢复

本工具采用标准原版 `rclone crypt` 加密与透明顺序分片（系统码 RS 校验片独立存放，绝不改动原始数据分片）。即使脱离 `Rclone Relay`，使用任意一台装有原版 `rclone` 的电脑即可独立恢复：

```powershell
# 1) 用原版 rclone 拉取所有数据分片（自动解密）
rclone copy mycrypt:backups ./restore --include "archive.part*of*.tar"

# 2) 按顺序直接拼回完整原文件（Windows CMD / PowerShell 或 Linux/macOS）
cmd /c copy /b archive.part001of003.tar+archive.part002of003.tar+archive.part003of003.tar archive.tar
# Linux / macOS:
# cat archive.part*of003.tar > archive.tar
```

---

## 安全、合规与免责声明

- **密钥隔离**：`config/rclone.conf`、`OpenList/`、`profiles/*.local.json` 与编译产物均已在 [.gitignore](.gitignore) 排除，二次开发或提交 PR 时切勿包含真实凭据。
- **OAuth2 只读内存说明**：为确保公用机零落盘，`rclone.conf` 仅在内存中只读加载，不回写磁盘；若使用 OneDrive 等启用刷新令牌轮换（rotating refresh token）的 OAuth2 远端，退出后内存中的新令牌不会回写覆盖原文件。
- **使用合规声明**：本工具仅作为开源 [rclone](https://github.com/rclone/rclone) 协议的本地客户端封装，不包含任何账号凭据、逆向接口、破解逻辑或绕过服务商认证/防滥用机制的功能。请确保仅备份与传输您合法拥有的数据，并遵守目标云存储服务商的服务条款（ToS）、共享设备管理规范及当地法律法规。
- **第三方许可与安全披露**：本项目采用 [GNU AGPL-3.0](LICENSE) 开源；内置编译的第三方依赖许可证与署名声明见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)，安全漏洞披露见 [SECURITY.md](SECURITY.md)，架构细节见 [docs/architecture.md](docs/architecture.md)，版本记录见 [CHANGELOG.md](CHANGELOG.md)。
