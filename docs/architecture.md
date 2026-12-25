# Rclone Relay 架构设计文档（v0.3）

## 1. 背景与设计约束

本工具面向 **超大单文件（数十至数百 GB 归档/镜像）客户端加密上传、公用高带宽机器免安装中转与可靠还原** 场景，围绕 5 条核心工程约束设计：

1. **端到端加密不可缺**：大文件裸传云端风险高，需经 `rclone crypt` 在本地客户端完成加密后再上传。
2. **公用机零污染与隔离**：不安装驱动（WinFsp）、不写注册表、不污染 `%APPDATA%`，支持拖入外置 U 盘上的 `rclone.conf`（明文或密码加密）并在纯内存中加载，任务结束后可一键清痕。
3. **带宽可控**：公用机多人共享，需要随时调整 `--bwlimit` 限速与并发数，避免占满带宽。
4. **解耦网盘与网关**：OpenList 只是可选的本地 WebDAV 代理之一，核心传输引擎不得绑定任何网盘名称、端口或单文件上限。
5. **消除硬编码与黑箱**：分片策略、触发阈值、分片大小、硬上限、目标 remote、超时/重试、停滞阈值全部函数化与参数化。

---

## 2. 分层架构

```
cmd/rclone-relay/              统一单文件原生 GUI + CLI 入口（含 .syso 图标与 DPI 清单）
├── internal/config/           字节表达式解析、Profile 预设加载与校验、rclone.conf 远端解析
├── internal/gateway/          可插拔前置网关接口 (Provider)
│   ├── none.go                直连模式（零网关依赖，适用 S3/R2/SFTP/WebDAV 等）
│   └── http_gateway.go        OpenList / 通用 HTTP 网关适配器（探活 + 启动钩子）
├── internal/rclone/           内置 rclone v1.76.1 Go 库封装（16 核心后端、纯内存 Storage、官方配置加解密、进程内流式 IO 与限速）
├── internal/engine/           核心引擎（100% 不感知 OpenList 或具体网盘，零子进程、零 --rc 端口）
│   ├── plan.go                纯函数分片与 RS 纠删冗余规划器 BuildSlicePlan
│   ├── verify.go              双哈希流式回读、HTTP Range 区间抽检与 MD5/SHA-256 核验
│   ├── erasure.go             系统码 Reed-Solomon 零临时盘编码器与自动自愈还原引擎
│   ├── safety.go              防误删安全闸门 CheckSafeToDelete（支持 Windows ReparsePoint）
│   ├── upload.go              进程内直传 + SectionReader 流式分卷 + 双哈希断点续传 + RS 纠删片 + 远端清单
│   ├── restore.go             零临时盘流式还原（按 FileName 分组 + 尾部缺片拦截 + 自动 RS 自愈）
│   ├── doctor.go              通用环境自检（含内置引擎、完整性级别与可选孤儿分片体检）
│   └── cleanup.go             公用机运行期痕量清理
└── internal/nativeui/         纯 Go 零 CGO 原生 Win32 桌面界面（app / controls / actions / paint / layout / theme / password / win32 模块化拆分）
```

---

## 3. 核心接口契约

### 3.1 可插拔网关接口（`internal/gateway/gateway.go`）

```go
type Provider interface {
    Name() string
    Type() string
    Enabled() bool
    Status(ctx context.Context) Status
    Start(ctx context.Context) error
}
```

- `gateway.type = "none"`：返回 `NoneProvider`，核心引擎、自检与桌面界面完全跳过网关逻辑，直连 `rclone.conf` 中的任何远端。
- `gateway.type = "openlist"` 或 `"http"`：返回 `HTTPProvider`，按 Profile 指定的 `host`、`port`、`health_path`、`start_command`、`work_dir` 做探活与拉起，完全解耦路径与端口。

### 3.2 纯函数分片规划（`internal/engine/plan.go`）

`BuildSlicePlan(sourcePath, totalBytes, TransferConfig) (SlicePlan, error)` 根据输入参数动态决策：
- `slice_mode = "never"`：仅直传。
- `slice_mode = "always"`：按 `slice_size` 强制切分（支持 `512M`、`3.5G`、`7G` 等任意数值）。
- `slice_mode = "auto"`：仅当 `slice_threshold > 0 && totalBytes > slice_threshold` 时切分。
- `hard_max_slice > 0` 时自动校验 `slice_size <= hard_max_slice`（例如 OpenList 网关预设设为 `8G`，直连 S3 预设设为 `0` 不限）。
- 上传阶段通过 `io.NewSectionReader(file, part.Offset, part.Length)` 绑定每片精确偏移，从结构上杜绝部分续传时文件指针错位问题。
- 分片采用自描述命名 `<base>.part001of015<ext>`（还原端同时向后兼容旧格式 `<base>.part001<ext>`），在无云端清单文件的前提下也能可靠识别尾部缺片与中途变更分片大小导致的方案冲突。
- 上传阶段边传边单遍双算整文件 MD5 与 SHA-256（利用状态快照确保重试不重复喂字节、零二次读盘），并在每片校验通过后原子更新本地渐进回执（`logs/receipts/<文件名>.receipt.json`），全部完成后写入约 2 KB 的远端明文清单 `<文件名>.relay.json`（支持跨机续传与自动 SHA-256 校验）。
- 校验支持 4 档：`full`（远端 MD5 或流式全量回读 SHA-256）、`sample`（单对象直接 `StatRemote` 绕过目录缓存 + 首尾与随机 2 处 1 MiB Range 抽检）、`quick`（单对象 `StatRemote` 大小校验）、`none`。
- 可选系统码 Reed-Solomon 纠删冗余（`parity_shards = 1..32`）：原始 `K` 个数据分片 100% 保持原样（零格式锁定），`parityShardReaderAt` 以自适应条带缓存（最大 4 MiB、总缓冲预算 `<= 16 MiB`、零临时盘）实时流式算出 `P` 个校验片，大幅减少大文件机械盘寻道；还原时如遇任意 `<= P` 片缺失或静默损坏，自动切换至 `restoreWithErasureHeal` 复用本地已校验分片并以有界并发（受 `transfers` 上限约束）通过 `os.File.WriteAt` 流式无损重建，同时按清单校验每个远端分片 SHA-256，剔除损坏分片并尝试其他组合。

### 3.3 内置 rclone 引擎与纯内存密钥模型（`internal/rclone/`）

- 直接编译链接 `github.com/rclone/rclone`（含 `crypt`/`chunker`/`local`/`webdav`/`s3`/`sftp`/`smb`/`ftp`/`b2`/`onedrive`/`drive` 等 16 个核心后端），无需外部 `rclone.exe`，不派生子进程，不监听 `--rc` 回环端口。
- 通过自定义纯内存 `MemoryStorage` 实现 `rclone/fs/config.Storage`，加载明文或 `RCLONE_ENCRYPT_V0` 加密 `rclone.conf` 后仅驻留进程内存，绝不写入系统 `%APPDATA%` 或回写覆盖用户 U 盘原文件。
- `LooksLikeRcloneConf` 支持在图标拖放启动与窗口 `WM_DROPFILES` 时自动区分 `rclone.conf`（明文/加密）与待传输大文件；加密配置通过原生 Win32 遮罩密码弹窗在内存中解锁，并支持一键导出官方 `RCLONE_ENCRYPT_V0` 加密配置。

### 3.4 纯原生 Win32 桌面界面模型（`internal/nativeui/`）

- 零浏览器、零 WebView2、零本地 HTTP 监听端口、零 CGO；纯 Go 标准库 `syscall` 调用 Win32/ComCtl32 v6/ComDlg32/DWM API。
- 内嵌 PE 资源清单（`scripts/gen-rsrc.go` 生成 `rsrc_windows_amd64.syso`）提供 PerMonitorV2 高分屏缩放、ComCtl32 v6 现代控件样式与多尺寸应用图标。
- 主窗口消息循环通过 `runtime.LockOSThread()` 严格单线程运行，后台上传/还原/扫描/自检协程全部通过 `PostMessageW(WM_APP+1)` 线程安全回调至 UI 线程，原生支持 `WM_DROPFILES` 文件拖拽、浅/深色双主题切换与传输中关闭二次确认。

---

## 4. 关键工程不变量

1. **零额外临时磁盘**：流式上传（`SectionReader → MD5 + rclone rcat stdin`）与流式还原（`rclone cat stdout → MD5 + output.assembling`）均使用固定 1MiB 缓冲，不占 C 盘 `%TEMP%`。
2. **绝不静默删源**：一律流式上传，校验全部通过且经 `CheckSafeToDelete` 放行后才通过单文件 `os.Remove`（绝不递归删目录）执行本地删除；校验失败时本地文件保持原样。
3. **缺片绝不静默拼坏**：还原前按 `(BaseName, Ext)` 精确分组，强制校验 `part001ofNNN..partNNNofNNN` 连续无中间/尾部空洞、无重复、无不同总片数方案混杂；每片核对读取字节数；校验完可选 `ExpectedMD5` 后才原子替换目标文件。
4. **本地网关目录隔离**：可选的本地 `OpenList/` 目录、真实 `config/rclone.conf` 与 `profiles/*.local.json` 均在 `.gitignore` 中排除，不会随公开仓库泄露。

---

## 5. 关键工程备忘

- **chunker 哈希行为**：rclone `chunker` 仅对严格大于 `chunk_size` 且被实际切块的对象返回 MD5；小于等于 `chunk_size` 的对象 `Hash(MD5)` 返回空串，因此完整校验阶段必须保留「远端 MD5 → 进程内流式回读 MD5」两段式兜底。
- **WebDAV 网关约束**：部分网盘 WebDAV 网关存在单对象体积硬上限（如 8 GB）或覆盖同名 0 字节文件返回 `405 Method Not Allowed`，可通过 Profile 中的 `hard_max_slice` 提前拦截，自检写探针统一采用时间戳唯一文件名并在测完后即刻删除。
- **公用机密钥隔离与 OAuth2 令牌说明**：`rclone.conf` 仅通过纯内存 `MemoryStorage` 载入（支持拖入明文与 `RCLONE_ENCRYPT_V0` 加密配置，兼容 `goconfig` 多行值），全程不触碰 `%APPDATA%` 也不回写磁盘；因此若使用 OneDrive 等采用轮换刷新令牌的 OAuth2 远端，会话内刷新得到的新令牌在退出后不会写回原 `rclone.conf`。

