package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"rclone-relay/internal/config"
	"rclone-relay/internal/engine"
	"rclone-relay/internal/gateway"
	"rclone-relay/internal/nativeui"
	"rclone-relay/internal/rclone"
)

var Version = "0.3.1-dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		if len(os.Args) <= 1 || isGUISubsystem() {
			showErrorDialog("Rclone Relay 启动失败", err.Error())
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return cmdGUI(nil)
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	switch sub {
	case "gui", "app":
		return cmdGUI(rest)
	case "upload":
		return cmdUpload(rest)
	case "restore":
		return cmdRestore(rest)
	case "list":
		return cmdList(rest)
	case "remotes":
		return cmdRemotes(rest)
	case "doctor":
		return cmdDoctor(rest)
	case "clean":
		return cmdClean(rest)
	case "version", "-v", "--version":
		fmt.Printf("rclone-relay %s | %s (%s/%s, %s)\n", Version, rclone.EmbeddedVersion(), runtime.GOOS, runtime.GOARCH, runtime.Version())
		return nil
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		if strings.HasPrefix(sub, "-") {
			return cmdGUI(args)
		}
		// Support dragging rclone.conf and/or backup files directly onto RcloneRelay.exe icon in Windows Explorer!
		if fi, err := os.Stat(args[0]); err == nil {
			if fi.IsDir() {
				return fmt.Errorf("暂不支持直接拖入文件夹（当前以单文件为单位传输）: %s\n请拖入单个备份文件或 rclone.conf 配置文件。", args[0])
			}
			return cmdGUIDroppedFiles(args)
		}
		printUsage()
		return fmt.Errorf("未知子命令: %q", sub)
	}
}

func printUsage() {
	fmt.Print(`rclone-relay — 单文件内置 rclone 加密大文件流式传输与还原工具（纯原生桌面 GUI + CLI）

用法:
  rclone-relay                          默认启动 Windows 原生桌面窗口（内置 rclone 引擎、零外部 exe、零本地端口）
  rclone-relay <文件/rclone.conf>       直接拖放到 RcloneRelay.exe 图标上自动识别 rclone.conf 或待传文件
  rclone-relay gui     [flags]          启动原生桌面窗口（支持 -config / -profile）
  rclone-relay upload  [flags]          命令行上传（支持自动/强制分片、续传、限速、校验）
  rclone-relay restore [flags]          流式分卷还原（零额外临时盘、缺片拦截、MD5 校验）
  rclone-relay list    [flags]          列举云端目录中的分卷组与完整性
  rclone-relay remotes [flags]          解析 rclone.conf（支持交互输入或 RCLONE_CONFIG_PASS 解密）并列出远端链
  rclone-relay doctor  [flags]          环境与网关/远端连通性自检
  rclone-relay clean   [flags]          清理公用机运行期日志、缓存与临时文件
  rclone-relay version                  显示版本与内置 rclone 引擎信息
`)
}

func resolveBaseDir() string {
	if wd, err := os.Getwd(); err == nil {
		if _, e := os.Stat(filepath.Join(wd, "profiles")); e == nil {
			return wd
		}
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if _, e := os.Stat(filepath.Join(dir, "profiles")); e == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if _, e := os.Stat(filepath.Join(parent, "profiles")); e == nil {
			return parent
		}
		return dir
	}
	wd, _ := os.Getwd()
	return wd
}

func loadInitialProfile(baseDir, explicitProfile, explicitConf string) (config.Profile, error) {
	var p config.Profile
	var err error
	if strings.TrimSpace(explicitProfile) != "" {
		p, err = config.LoadProfile(config.ResolveRel(baseDir, explicitProfile))
		if err != nil {
			return p, err
		}
	} else {
		p = config.DefaultProfile()
		candidates := []string{
			filepath.Join(baseDir, "profiles", "active.local.json"),
			filepath.Join(baseDir, "profiles", "default.json"),
			filepath.Join(baseDir, "profiles", "default.example.json"),
		}
		// If a local OpenList directory exists alongside the workspace, prefer the openlist example only when no custom active profile exists.
		if _, stErr := os.Stat(filepath.Join(baseDir, "OpenList")); stErr == nil {
			candidates = []string{
				filepath.Join(baseDir, "profiles", "active.local.json"),
				filepath.Join(baseDir, "profiles", "openlist-gateway.local.json"),
				filepath.Join(baseDir, "profiles", "openlist-gateway.example.json"),
				filepath.Join(baseDir, "profiles", "default.example.json"),
			}
		}
		for _, c := range candidates {
			if loaded, lErr := config.LoadProfile(c); lErr == nil {
				p = loaded
				break
			}
		}
	}
	if strings.TrimSpace(explicitConf) != "" {
		p.Rclone.ConfigPath = explicitConf
	}
	return p, p.Validate()
}

func sigContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// ensureCLIConfigUnlocked loads plain or encrypted rclone.conf into RAM for CLI commands.
// If encrypted and RCLONE_CONFIG_PASS is unset, prompts interactively on TTY (up to 3 attempts).
func ensureCLIConfigUnlocked(cfgPath string) ([]config.RemoteInfo, error) {
	cfgPath = strings.TrimSpace(cfgPath)
	if cfgPath == "" {
		rclone.ActiveSession().LoadEmpty()
		return nil, nil
	}
	sess := rclone.ActiveSession()
	remotes, err := sess.LoadFile(cfgPath, "")
	if err == nil {
		return remotes, nil
	}
	if !errors.Is(err, rclone.ErrConfigPasswordRequired) {
		return nil, err
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return nil, fmt.Errorf("%w（当前为非交互终端，请先设置环境变量 RCLONE_CONFIG_PASS）", rclone.ErrConfigPasswordRequired)
	}
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt == 1 {
			fmt.Fprintf(os.Stderr, "检测到加密配置 (%s)，请输入解密密码: ", filepath.Base(cfgPath))
		} else {
			fmt.Fprintf(os.Stderr, "密码不正确，请重试 (%d/3): ", attempt)
		}
		pwBytes, rErr := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		if rErr != nil {
			return nil, fmt.Errorf("读取解密密码失败: %w", rErr)
		}
		remotes, err = sess.LoadFile(cfgPath, string(pwBytes))
		if err == nil {
			return remotes, nil
		}
	}
	return nil, err
}

func cmdGUI(args []string) error {
	fs := flag.NewFlagSet("gui", flag.ContinueOnError)
	profilePath := fs.String("profile", "", "指定配置预设 JSON 路径")
	confPath := fs.String("config", "", "指定 rclone.conf 路径（支持明文或密码加密）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var droppedSrc string
	explicitConf := *confPath
	for _, pos := range fs.Args() {
		fi, err := os.Stat(pos)
		if err != nil {
			continue
		}
		if fi.IsDir() {
			return fmt.Errorf("暂不支持直接拖入文件夹（当前以单文件为单位传输）: %s", pos)
		}
		if isConf, _ := rclone.LooksLikeRcloneConf(pos); isConf && explicitConf == "" {
			explicitConf = pos
		} else if droppedSrc == "" {
			droppedSrc = pos
		}
	}

	baseDir := resolveBaseDir()
	prof, err := loadInitialProfile(baseDir, *profilePath, explicitConf)
	if err != nil {
		return err
	}
	return nativeui.RunWithOptions(nativeui.LaunchOptions{
		BaseDir:       baseDir,
		Profile:       prof,
		Version:       Version,
		InitialSource: droppedSrc,
	})
}

func cmdGUIDroppedFiles(paths []string) error {
	var confPath, srcPath string
	var skippedDir string
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if fi.IsDir() {
			if skippedDir == "" {
				skippedDir = p
			}
			continue
		}
		if isConf, _ := rclone.LooksLikeRcloneConf(p); isConf && confPath == "" {
			confPath = p
		} else if srcPath == "" {
			srcPath = p
		}
	}
	if confPath == "" && srcPath == "" && skippedDir != "" {
		return fmt.Errorf("暂不支持直接拖入文件夹（当前以单文件为单位传输）: %s", skippedDir)
	}
	baseDir := resolveBaseDir()
	prof, err := loadInitialProfile(baseDir, "", confPath)
	if err != nil {
		return err
	}
	return nativeui.RunWithOptions(nativeui.LaunchOptions{
		BaseDir:       baseDir,
		Profile:       prof,
		Version:       Version,
		InitialSource: srcPath,
	})
}

func cmdUpload(args []string) error {
	fs := flag.NewFlagSet("upload", flag.ContinueOnError)
	profilePath := fs.String("profile", "", "配置预设 JSON 路径")
	confPath := fs.String("config", "", "rclone.conf 路径（支持明文或密码加密）")
	src := fs.String("src", "", "本地待上传文件路径（必填）")
	dst := fs.String("dst", "", "完整远端目标（如 mychunk:backups，优先于 -remote/-remote-path）")
	remote := fs.String("remote", "", "远端 remote 名称")
	remotePath := fs.String("remote-path", "", "远端目录路径")
	sliceMode := fs.String("slice-mode", "", "分片模式: auto | always | never")
	sliceThresh := fs.String("slice-threshold", "", "自动分片阈值（如 8G、0 表示关闭）")
	sliceSize := fs.String("slice-size", "", "每片大小（如 7G、512M）")
	hardMax := fs.String("hard-max", "", "分片硬上限（如 8G、0 表示不限）")
	parity := fs.Int("parity", -1, "RS 纠删冗余片数（0 关闭，1..32，可容忍丢/坏 N 片）")
	bwlimit := fs.String("bwlimit", "", "带宽限速（如 20M、500K、0 不限速）")
	transfers := fs.Int("transfers", 0, "直传模式并发数 (1..32)")
	verify := fs.String("verify", "", "校验档位: full | sample | quick | none")
	resume := fs.String("resume", "", "是否启用分片断点续传: true | false")
	deleteLocal := fs.Bool("delete-local", false, "校验全部通过后删除本地源文件（必经安全闸门）")
	autoStartGw := fs.Bool("start-gateway", false, "若预设启用了网关且离线，尝试自动启动")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*src) == "" {
		return errors.New("必须指定 -src 待上传文件路径")
	}

	baseDir := resolveBaseDir()
	prof, err := loadInitialProfile(baseDir, *profilePath, *confPath)
	if err != nil {
		return err
	}
	if *remote != "" {
		prof.Rclone.Remote = *remote
	}
	if *remotePath != "" {
		prof.Rclone.RemotePath = *remotePath
	}
	if *sliceMode != "" {
		prof.Transfer.SliceMode = *sliceMode
	}
	if *sliceThresh != "" {
		prof.Transfer.SliceThreshold = *sliceThresh
	}
	if *sliceSize != "" {
		prof.Transfer.SliceSize = *sliceSize
	}
	if *hardMax != "" {
		prof.Transfer.HardMaxSlice = *hardMax
	}
	if *parity >= 0 {
		prof.Transfer.ParityShards = *parity
	}
	if *bwlimit != "" {
		prof.Transfer.BandwidthLimit = *bwlimit
	}
	if *transfers > 0 {
		prof.Transfer.Transfers = *transfers
	}
	if *verify != "" {
		prof.Transfer.VerifyMode = *verify
	}
	if *resume == "true" {
		prof.Transfer.Resume = true
	} else if *resume == "false" {
		prof.Transfer.Resume = false
	}
	if *deleteLocal {
		prof.Transfer.DeleteLocal = true
	}
	if err := prof.Validate(); err != nil {
		return err
	}

	dest := strings.TrimSpace(*dst)
	if dest == "" {
		dest, err = config.Destination(prof.Rclone.Remote, prof.Rclone.RemotePath)
		if err != nil {
			return err
		}
	}

	ctx, cancel := sigContext()
	defer cancel()

	gw, err := gateway.New(prof.Gateway, baseDir)
	if err != nil {
		return err
	}
	if gw.Enabled() && !gw.Status(ctx).Online {
		if *autoStartGw {
			fmt.Printf("网关 %s 未在线，正在尝试启动…\n", gw.Name())
			if err := gw.Start(ctx); err != nil {
				return err
			}
		} else {
			return fmt.Errorf("前置网关 %s 未运行（可加 -start-gateway 或先启动网关）", gw.Name())
		}
	}

	cfg := config.DiscoverRcloneConfig(prof.Rclone.ConfigPath, baseDir)
	if _, err := ensureCLIConfigUnlocked(cfg); err != nil {
		return err
	}
	client, err := rclone.NewClient("", cfg, filepath.Join(baseDir, ".cache"), prof.Transfer)
	if err != nil {
		return err
	}

	printer := &cliProgressPrinter{}
	res, err := engine.Upload(ctx, client, engine.UploadRequest{
		TaskID:        fmt.Sprintf("cli-%d", time.Now().Unix()),
		SourcePath:    *src,
		Destination:   dest,
		Transfer:      prof.Transfer,
		LogDir:        filepath.Join(baseDir, "logs"),
		ProtectedDirs: []string{baseDir},
	}, func(snap engine.ProgressSnapshot) {
		printer.PrintUpload(snap)
	})
	if err != nil {
		return err
	}
	fmt.Printf("完成: mode=%s parts=%d parity=%d skipped=%d deletedLocal=%v elapsed=%s\n",
		res.Mode, res.PartCount, res.ParityCount, res.SkippedParts, res.DeletedLocal, res.Elapsed.Round(time.Millisecond))
	if res.MD5 != "" {
		fmt.Printf("完整 MD5   : %s\n", res.MD5)
	}
	if res.SHA256 != "" {
		fmt.Printf("完整 SHA256: %s\n", res.SHA256)
	}
	if res.ReceiptPath != "" {
		fmt.Printf("回执: %s\n", res.ReceiptPath)
	}
	return nil
}

func cmdRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	profilePath := fs.String("profile", "", "配置预设 JSON 路径")
	confPath := fs.String("config", "", "rclone.conf 路径（支持明文或密码加密）")
	remoteDir := fs.String("remote-dir", "", "云端分卷目录（如 mychunk:backups）")
	baseName := fs.String("base", "", "原文件名或基名（如 archive.tar 或 archive，单组可留空）")
	outPath := fs.String("out", "", "本地输出路径（必填）")
	expectedMD5 := fs.String("expected-md5", "", "期望完整校验值（支持 32 位 MD5 或 64 位 SHA-256，可选）")
	expectedHash := fs.String("expected-hash", "", "期望完整校验值别名（支持 32 位 MD5 或 64 位 SHA-256，可选）")
	bwlimit := fs.String("bwlimit", "", "下载限速（如 20M、0 不限速）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*outPath) == "" {
		return errors.New("必须指定 -out 本地保存路径")
	}

	baseDir := resolveBaseDir()
	prof, err := loadInitialProfile(baseDir, *profilePath, *confPath)
	if err != nil {
		return err
	}
	if *bwlimit != "" {
		prof.Transfer.BandwidthLimit = *bwlimit
	}
	target := strings.TrimSpace(*remoteDir)
	if target == "" {
		target, err = config.Destination(prof.Rclone.Remote, prof.Rclone.RemotePath)
		if err != nil {
			return err
		}
	}

	cfg := config.DiscoverRcloneConfig(prof.Rclone.ConfigPath, baseDir)
	if _, err := ensureCLIConfigUnlocked(cfg); err != nil {
		return err
	}
	client, err := rclone.NewClient("", cfg, filepath.Join(baseDir, ".cache"), prof.Transfer)
	if err != nil {
		return err
	}

	ctx, cancel := sigContext()
	defer cancel()

	expHash := strings.TrimSpace(*expectedHash)
	if expHash == "" {
		expHash = strings.TrimSpace(*expectedMD5)
	}
	printer := &cliProgressPrinter{}
	res, err := engine.Restore(ctx, client, engine.RestoreRequest{
		TaskID:      fmt.Sprintf("cli-rs-%d", time.Now().Unix()),
		RemoteDir:   target,
		BaseName:    *baseName,
		OutputPath:  *outPath,
		ExpectedMD5: expHash,
		StallSec:    prof.Transfer.StallSeconds,
	}, func(snap engine.ProgressSnapshot) {
		printer.PrintRestore(snap)
	})
	if err != nil {
		return err
	}
	fmt.Printf("还原完成: %s (%s, %d 片)\n", res.OutputPath, config.FormatBytes(res.TotalBytes), res.PartCount)
	if res.Healed {
		fmt.Printf("RS 自愈 : 已无损重建缺失/损坏分片 %v\n", res.HealedParts)
	}
	fmt.Printf("完整 MD5   : %s\n完整 SHA256: %s\n耗时: %s\n",
		res.MD5, res.SHA256, res.Elapsed.Round(time.Millisecond))
	return nil
}

func cmdList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	profilePath := fs.String("profile", "", "配置预设 JSON 路径")
	confPath := fs.String("config", "", "rclone.conf 路径（支持明文或密码加密）")
	remoteDir := fs.String("remote-dir", "", "云端分卷目录")
	asJSON := fs.Bool("json", false, "以 JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	baseDir := resolveBaseDir()
	prof, err := loadInitialProfile(baseDir, *profilePath, *confPath)
	if err != nil {
		return err
	}
	target := strings.TrimSpace(*remoteDir)
	if target == "" {
		target, err = config.Destination(prof.Rclone.Remote, prof.Rclone.RemotePath)
		if err != nil {
			return err
		}
	}
	cfg := config.DiscoverRcloneConfig(prof.Rclone.ConfigPath, baseDir)
	if _, err := ensureCLIConfigUnlocked(cfg); err != nil {
		return err
	}
	client, err := rclone.NewClient("", cfg, filepath.Join(baseDir, ".cache"), prof.Transfer)
	if err != nil {
		return err
	}

	ctx, cancel := sigContext()
	defer cancel()

	groups, err := engine.ListSliceGroups(ctx, client, target)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(groups)
	}
	if len(groups) == 0 {
		fmt.Printf("目录 %s 下未发现分卷文件。\n", target)
		return nil
	}
	for _, g := range groups {
		countStr := fmt.Sprintf("%d", g.Count)
		if g.ExpectedCount > 0 {
			countStr = fmt.Sprintf("%d/%d", g.Count, g.ExpectedCount)
		}
		if g.ParityCount > 0 {
			countStr += fmt.Sprintf("+%dRS", g.ParityCount)
		}
		status := "完整"
		if len(g.MixedTotals) > 0 {
			status = fmt.Sprintf("分片方案冲突:%v", g.MixedTotals)
		} else if len(g.ParityMixedTotals) > 0 || len(g.ParityDupParts) > 0 {
			prefix := "纠删片方案冲突"
			if g.Complete {
				prefix = "数据片完整（纠删片冲突）"
			}
			status = fmt.Sprintf("%s(totals:%v dup:%v)", prefix, g.ParityMixedTotals, g.ParityDupParts)
		} else if !g.Complete && g.HealPossible {
			status = fmt.Sprintf("可 RS 自愈（缺片:%v，含 %d 校验片）", g.MissingParts, g.ParityCount)
		} else if !g.Complete {
			status = fmt.Sprintf("缺片:%v 重复:%v", g.MissingParts, g.DupParts)
		} else if g.LegacyFormat {
			status = "完整（旧格式，无总片数标记）"
		} else if g.HasManifest && g.ParityCount > 0 {
			status = fmt.Sprintf("完整（含 %d RS 纠删片 + 清单）", g.ParityCount)
		} else if g.HasManifest {
			status = "完整（含校验清单）"
		}
		fmt.Printf("  · %-32s %11s 片  %10s  [%s]\n", g.SuggestedName, countStr, config.FormatBytes(g.TotalBytes), status)
	}
	return nil
}

func cmdRemotes(args []string) error {
	fs := flag.NewFlagSet("remotes", flag.ContinueOnError)
	confPath := fs.String("config", "", "rclone.conf 路径")
	asJSON := fs.Bool("json", false, "以 JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}
	baseDir := resolveBaseDir()
	cfg := config.DiscoverRcloneConfig(*confPath, baseDir)
	if cfg == "" {
		return errors.New("未找到 rclone.conf，请用 -config 指定")
	}
	remotes, err := ensureCLIConfigUnlocked(cfg)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(remotes)
	}
	fmt.Printf("配置文件: %s\n", cfg)
	for _, rm := range remotes {
		fmt.Printf("  · %-16s type=%-10s chain=%s\n", rm.Name, rm.Type, strings.Join(rm.Chain, " -> "))
	}
	return nil
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	profilePath := fs.String("profile", "", "配置预设 JSON 路径")
	confPath := fs.String("config", "", "rclone.conf 路径（支持明文或密码加密）")
	asJSON := fs.Bool("json", false, "以 JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}
	baseDir := resolveBaseDir()
	prof, err := loadInitialProfile(baseDir, *profilePath, *confPath)
	if err != nil {
		return err
	}
	if cfg := config.DiscoverRcloneConfig(prof.Rclone.ConfigPath, baseDir); cfg != "" {
		if _, err := ensureCLIConfigUnlocked(cfg); err != nil {
			return fmt.Errorf("解锁 rclone.conf 失败: %w", err)
		}
	}
	gw, err := gateway.New(prof.Gateway, baseDir)
	if err != nil {
		return err
	}
	ctx, cancel := sigContext()
	defer cancel()

	rep := engine.RunDoctor(ctx, prof, gw, baseDir)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	for _, c := range rep.Checks {
		tag := strings.ToUpper(c.Status)
		fmt.Printf("  [%-4s] %-22s %s\n", tag, c.Name, c.Detail)
	}
	if rep.Failed > 0 {
		return fmt.Errorf("自检存在 %d 项失败", rep.Failed)
	}
	return nil
}

func cmdClean(args []string) error {
	fs := flag.NewFlagSet("clean", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "仅预览待清理文件，不执行删除")
	if err := fs.Parse(args); err != nil {
		return err
	}
	baseDir := resolveBaseDir()
	rep := engine.RunCleanup(filepath.Join(baseDir, "logs"), filepath.Join(baseDir, ".cache"), *dryRun)
	if *dryRun {
		fmt.Printf("预览模式：发现 %d 个可清理文件。\n", len(rep.Found))
		for _, f := range rep.Found {
			fmt.Printf("  · %s\n", f)
		}
		return nil
	}
	fmt.Printf("已清理 %d / %d 个运行期残留文件。\n", len(rep.Removed), len(rep.Found))
	for _, n := range rep.Notes {
		fmt.Printf("提示: %s\n", n)
	}
	return nil
}

// cliProgressPrinter throttles repetitive CLI status lines (1s while progressing,
// 15s when stalled at identical bytes/phase such as waiting for OpenList upstream commit)
// while always printing phase transitions and terminal snapshots immediately.
type cliProgressPrinter struct {
	mu        sync.Mutex
	lastPrint time.Time
	lastPhase string
	lastDone  int64
	lastMsg   string
}

func (p *cliProgressPrinter) shouldPrint(snap engine.ProgressSnapshot) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	changed := snap.Phase != p.lastPhase || snap.Message != p.lastMsg
	unchangedBytes := snap.DoneBytes == p.lastDone && !changed
	if !snap.Active || changed {
		p.lastPrint = now
		p.lastPhase = snap.Phase
		p.lastDone = snap.DoneBytes
		p.lastMsg = snap.Message
		return true
	}
	interval := time.Second
	if snap.Stalled && unchangedBytes {
		interval = 15 * time.Second
	}
	if now.Sub(p.lastPrint) < interval {
		return false
	}
	p.lastPrint = now
	p.lastPhase = snap.Phase
	p.lastDone = snap.DoneBytes
	p.lastMsg = snap.Message
	return true
}

func (p *cliProgressPrinter) PrintUpload(snap engine.ProgressSnapshot) {
	if !p.shouldPrint(snap) {
		return
	}
	spd := "-"
	if snap.Stalled {
		spd = "等待中"
	} else if snap.SpeedBps >= 1024 {
		spd = config.FormatBytes(int64(snap.SpeedBps)) + "/s"
	}
	fmt.Printf("[%s] %.1f%% (%s / %s) 速度:%s %s\n",
		snap.Phase, snap.Percent,
		config.FormatBytes(snap.DoneBytes), config.FormatBytes(snap.TotalBytes),
		spd, snap.Message)
}

func (p *cliProgressPrinter) PrintRestore(snap engine.ProgressSnapshot) {
	if !p.shouldPrint(snap) {
		return
	}
	fmt.Printf("[%s] %.1f%% (%s / %s) %s\n",
		snap.Phase, snap.Percent,
		config.FormatBytes(snap.DoneBytes), config.FormatBytes(snap.TotalBytes),
		snap.Message)
}
