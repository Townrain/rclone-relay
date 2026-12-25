# Contributing to Rclone Relay

感谢你对 Rclone Relay 的关注与贡献！

## 开发环境要求

- **Go 1.26+**（零 CGO，支持在 Windows / Linux / macOS 上开发与交叉编译）
- Windows 桌面端开发需要 Windows 10/11（纯 Go Win32 `syscall`，无需安装 C 编译器或 WebView2 SDK）

## 本地验证清单

提交 PR 前请确认以下检查全部通过：

```powershell
go vet ./...
go test -v -count=1 ./...
```

如修改了 Windows 资源或图标（[scripts/gen-rsrc.go](scripts/gen-rsrc.go)），请重新生成资源文件：

```powershell
go run scripts/gen-rsrc.go -out cmd/rclone-relay/rsrc_windows_amd64.syso
```

## 隐私与安全红线

- **严禁提交真实密钥与个人配置**：切勿提交真实的 `rclone.conf`、`profiles/*.local.json`、`OpenList/`、真实邮箱/IP/域名或个人路径。
- **严禁弱化数据完整性不变量**：不得绕过安全删源闸门（`CheckSafeToDelete`）、缺片/尾部截断拦截或校验失败保护。

## 维护：同步上游 rclone 与自动发版

- **GitHub Actions 定时同步**：[.github/workflows/sync-rclone-upstream.yml](.github/workflows/sync-rclone-upstream.yml) 每日 04:00 UTC 检测 `github.com/rclone/rclone@latest`，发现新版本且测试通过后默认提交 PR（`bot/update-rclone`）。如需免审核直接提交并发布 Release，可在仓库 `Settings -> Secrets and variables -> Actions -> Variables` 添加变量 `AUTO_RELEASE_ON_RCLONE_UPDATE = true`。
- **本地同步打包**：运行 `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\update-rclone.ps1` 即可自动升级 `go.mod` 中的 `rclone`、跑完测试并产出便携包。

## 许可协议

向本仓库提交的代码贡献默认同意以 [GNU Affero General Public License v3.0 (AGPL-3.0)](LICENSE) 发布。
