//go:build windows

package nativeui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"rclone-relay/internal/config"
	"rclone-relay/internal/engine"
	"rclone-relay/internal/gateway"
	"rclone-relay/internal/rclone"
)

func (a *App) loadInitialData() {
	a.profiles, _ = config.ListProfiles(a.profilesDir)
	cfgPath := config.DiscoverRcloneConfig(a.profile.Rclone.ConfigPath, a.baseDir)
	if cfgPath != "" && !rclone.IsEncryptedFile(cfgPath) {
		if rms, err := rclone.ActiveSession().LoadFile(cfgPath, ""); err == nil {
			a.remotes = rms
			a.appendLog(fmt.Sprintf("[引擎] %s | 已加载配置: %s（%d 个远端）", rclone.EmbeddedVersion(), cfgPath, len(rms)))
		}
	} else if cfgPath == "" {
		rclone.ActiveSession().LoadEmpty()
		a.appendLog(fmt.Sprintf("[引擎] %s | 尚未载入 rclone.conf，可直接拖入配置文件自动识别", rclone.EmbeddedVersion()))
	}
	a.populatePresets()
	a.applyProfileToUI(a.profile)
}

// loadRcloneConfigInteractive loads a plain or RCLONE_ENCRYPT_V0 encrypted rclone.conf into RAM.
// When encrypted, pops a native Win32 password dialog and retries cleanly on wrong password.
func (a *App) loadRcloneConfigInteractive(cfgPath string, silentIfCancelled bool) bool {
	cfgPath = strings.TrimSpace(cfgPath)
	if cfgPath == "" {
		return false
	}
	sess := rclone.ActiveSession()
	rms, err := sess.LoadFile(cfgPath, "")
	for err != nil {
		if !errors.Is(err, rclone.ErrConfigPasswordRequired) && !strings.Contains(err.Error(), "解密") {
			msgBox(a.hwnd, "加载 rclone.conf 失败", err.Error(), mbOK|mbIconError)
			return false
		}
		prompt := fmt.Sprintf("检测到加密配置文件：\n%s\n\n请输入解密密码（仅在内存中解锁，不落盘）：", filepath.Base(cfgPath))
		if !errors.Is(err, rclone.ErrConfigPasswordRequired) {
			prompt = fmt.Sprintf("密码不正确，请重新输入 %s 的解密密码：", filepath.Base(cfgPath))
		}
		pass, ok := a.promptPasswordDialog("解锁加密 rclone.conf", prompt)
		if !ok {
			if !silentIfCancelled {
				a.appendLog("[密钥] 已取消解锁加密配置: " + cfgPath)
			}
			return false
		}
		rms, err = sess.LoadFile(cfgPath, pass)
	}

	a.remotes = rms
	a.profile.Rclone.ConfigPath = cfgPath
	setWindowText(a.editCfgConf, cfgPath)

	curSel := a.selectedRemoteName(a.cmbRemote)
	found := false
	for _, rm := range rms {
		if rm.Name == curSel {
			found = true
			break
		}
	}
	if !found && len(rms) > 0 {
		best := rms[0].Name
		bestDepth := len(rms[0].Chain)
		for _, rm := range rms[1:] {
			if len(rm.Chain) > bestDepth {
				best = rm.Name
				bestDepth = len(rm.Chain)
			}
		}
		curSel = best
		a.profile.Rclone.Remote = best
	}
	a.renderRemotes(curSel)

	_, isEnc, _ := sess.Info()
	modeTag := "明文"
	if isEnc {
		modeTag = "已内存解密"
	}
	names := make([]string, len(rms))
	for i, rm := range rms {
		names[i] = rm.Name
	}
	a.appendLog(fmt.Sprintf("[密钥] 已自动识别并载入 rclone.conf (%s): %s | 远端(%d): %s", modeTag, cfgPath, len(rms), strings.Join(names, ", ")))
	a.snap.Message = fmt.Sprintf("已载入配置（%d 个远端 · %s）", len(rms), modeTag)
	_, _, _ = procInvalidateRect.Call(a.hwnd, uintptr(unsafe.Pointer(&a.rcTeleCard)), 0)
	return true
}

func (a *App) handleDroppedFiles(paths []string) {
	var confPaths, dataPaths, dirPaths []string
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if fi.IsDir() {
			dirPaths = append(dirPaths, p)
			continue
		}
		if isConf, _ := rclone.LooksLikeRcloneConf(p); isConf {
			confPaths = append(confPaths, p)
		} else {
			dataPaths = append(dataPaths, p)
		}
	}
	for _, cp := range confPaths {
		a.loadRcloneConfigInteractive(cp, false)
	}
	if len(dataPaths) > 0 {
		a.switchTab(0)
		setWindowText(a.editSrc, dataPaths[0])
		a.updatePlanPreview()
		a.appendLog("[拖拽] 已载入本地源文件: " + dataPaths[0])
	}
	if len(dirPaths) > 0 && len(confPaths) == 0 && len(dataPaths) == 0 {
		msgBox(a.hwnd, "暂不支持文件夹", "当前引擎以单个大文件为单位流式传输，暂不支持直接拖入文件夹：\n"+dirPaths[0]+"\n\n请先打包归档，或拖入单个待上传文件 / rclone.conf。", mbOK|mbIconWarning)
	} else if len(dirPaths) > 0 {
		a.appendLog("[拖拽] 已忽略文件夹（仅支持单文件）: " + dirPaths[0])
	}
}

func (a *App) onExportEncryptedConf() {
	_, _, cnt := rclone.ActiveSession().Info()
	if cnt == 0 {
		msgBox(a.hwnd, "无可导出配置", "当前尚未载入有效的 rclone.conf，请先拖入或浏览加载配置文件。", mbOK|mbIconWarning)
		return
	}
	pass1, ok := a.promptPasswordDialog("设置配置加密密码 (1/2)", "请输入要为新 rclone.conf 设置的加密密码：\n（使用官方 rclone RCLONE_ENCRYPT_V0 格式，兼容原版 rclone）")
	if !ok || strings.TrimSpace(pass1) == "" {
		return
	}
	pass2, ok := a.promptPasswordDialog("确认配置加密密码 (2/2)", "请再次输入相同密码以确认：")
	if !ok {
		return
	}
	if pass1 != pass2 {
		msgBox(a.hwnd, "密码不一致", "两次输入的密码不一致，已取消导出。", mbOK|mbIconWarning)
		return
	}
	outPath := saveFileDialogWin32(a.hwnd, "保存加密后的 rclone.conf", "rclone 配置 (*.conf)|*.conf|所有文件 (*.*)|*.*", "rclone.encrypted.conf")
	if outPath == "" {
		return
	}
	if err := rclone.ActiveSession().ExportEncrypted(outPath, pass1); err != nil {
		msgBox(a.hwnd, "加密导出失败", err.Error(), mbOK|mbIconError)
		return
	}
	a.appendLog("[密钥] 已导出官方加密格式配置: " + outPath)
	msgBox(a.hwnd, "加密导出成功", "已保存官方加密版配置文件：\n"+outPath+"\n\n后续在公用机使用时，直接把该文件拖入 RcloneRelay.exe 输入密码即可在纯内存中解锁。", mbOK|mbIconInfo)
}

func (a *App) resolvedClient(p config.Profile) (*rclone.Client, error) {
	sessPath, _, _ := rclone.ActiveSession().Info()
	cfgPath := config.DiscoverRcloneConfig(p.Rclone.ConfigPath, a.baseDir)
	if sessPath != "" && (p.Rclone.ConfigPath == "" || rclone.SamePath(sessPath, cfgPath)) {
		cfgPath = sessPath
	}
	cacheDir := p.Rclone.CacheDir
	if strings.TrimSpace(cacheDir) == "" {
		cacheDir = a.cacheDir
	}
	return rclone.NewClient("", cfgPath, cacheDir, p.Transfer)
}

func (a *App) onStartUpload() {
	if a.isTaskActive() {
		msgBox(a.hwnd, "Rclone Relay", "已有任务正在运行，请等待完成或先取消当前任务。", mbOK|mbIconInfo)
		return
	}
	src := strings.TrimSpace(getWindowText(a.editSrc))
	if src == "" {
		msgBox(a.hwnd, "参数不完整", "请先选择或拖入要上传的本地源文件。", mbOK|mbIconWarning)
		return
	}
	if err := a.validateNumericInputs(); err != nil {
		msgBox(a.hwnd, "参数校验失败", err.Error(), mbOK|mbIconWarning)
		return
	}
	p := a.collectProfileFromUI()
	if err := p.Validate(); err != nil {
		msgBox(a.hwnd, "参数校验失败", err.Error(), mbOK|mbIconWarning)
		return
	}
	dest, err := config.Destination(p.Rclone.Remote, p.Rclone.RemotePath)
	if err != nil {
		msgBox(a.hwnd, "远端目标无效", err.Error(), mbOK|mbIconWarning)
		return
	}
	if p.Transfer.DeleteLocal {
		if msgBox(a.hwnd, "确认删除源文件选项", "您已勾选「全部校验通过后删除本地源文件」。\n仅在上传与校验全部通过且安全闸门放行后才会删除源文件。\n\n确认继续？", mbYesNo|mbIconWarning) != idYes {
			return
		}
	}

	gw, err := gateway.New(p.Gateway, a.baseDir)
	if err != nil {
		msgBox(a.hwnd, "网关配置错误", err.Error(), mbOK|mbIconError)
		return
	}
	if gw.Enabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		st := gw.Status(ctx)
		cancel()
		if !st.Online {
			msgBox(a.hwnd, "前置网关未就绪", fmt.Sprintf("前置网关 %s 未在线（%s），请先点击右上角「启动网关」或在「配置网关」切到直连模式。", gw.Name(), st.Detail), mbOK|mbIconWarning)
			return
		}
	}

	client, err := a.resolvedClient(p)
	if err != nil {
		msgBox(a.hwnd, "rclone 初始化失败", err.Error(), mbOK|mbIconError)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.taskMu.Lock()
	a.taskActive = true
	a.taskKind = "upload"
	a.cancelFn = cancel
	a.taskMu.Unlock()
	a.profile = p
	a.gw = gw
	a.syncSliceInputs()

	go func() {
		defer func() {
			cancel()
			a.taskMu.Lock()
			a.taskActive = false
			a.taskKind = ""
			a.cancelFn = nil
			a.taskMu.Unlock()
			a.postUI(func() { a.syncSliceInputs() })
		}()

		_, _ = engine.Upload(ctx, client, engine.UploadRequest{
			TaskID:        fmt.Sprintf("ui-%d", time.Now().Unix()),
			SourcePath:    src,
			Destination:   dest,
			Transfer:      p.Transfer,
			LogDir:        a.logDir,
			ProtectedDirs: []string{a.baseDir},
		}, func(snap engine.ProgressSnapshot) {
			a.postUI(func() { a.renderSnapshot(snap) })
		})
	}()
}

func (a *App) onScanRestore() {
	p := a.collectProfileFromUI()
	rem := a.selectedRemoteName(a.cmbRsRemote)
	rpath := strings.TrimSpace(getWindowText(a.editRsPath))
	dest, err := config.Destination(rem, rpath)
	if err != nil {
		msgBox(a.hwnd, "参数不完整", err.Error(), mbOK|mbIconWarning)
		return
	}
	client, err := a.resolvedClient(p)
	if err != nil {
		msgBox(a.hwnd, "rclone 初始化失败", err.Error(), mbOK|mbIconError)
		return
	}

	enableWin(a.btnScanRestore, false)
	lvClear(a.lvRestore)
	lvAddRow(a.lvRestore, 0, "正在扫描云端分卷…", "-", "-", "请稍候")

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		groups, scanErr := engine.ListSliceGroups(ctx, client, dest)
		a.postUI(func() {
			enableWin(a.btnScanRestore, true)
			lvClear(a.lvRestore)
			a.restoreGroups = groups
			if scanErr != nil {
				lvAddRow(a.lvRestore, 0, "扫描失败", "-", "-", scanErr.Error())
				return
			}
			if len(groups) == 0 {
				lvAddRow(a.lvRestore, 0, "未发现分卷文件", "0", "-", dest)
				return
			}
			for i, g := range groups {
				countStr := strconv.Itoa(g.Count)
				if g.ExpectedCount > 0 {
					countStr = fmt.Sprintf("%d/%d", g.Count, g.ExpectedCount)
				}
				if g.ParityCount > 0 {
					countStr += fmt.Sprintf("+%dRS", g.ParityCount)
				}
				status := "完整"
				if len(g.MixedTotals) > 0 {
					status = fmt.Sprintf("方案冲突 %v", g.MixedTotals)
				} else if len(g.ParityMixedTotals) > 0 || len(g.ParityDupParts) > 0 {
					prefix := "纠删片方案冲突"
					if g.Complete {
						prefix = "数据片完整（纠删片冲突）"
					}
					status = fmt.Sprintf("%s totals:%v dup:%v", prefix, g.ParityMixedTotals, g.ParityDupParts)
				} else if !g.Complete && g.HealPossible {
					status = fmt.Sprintf("可 RS 自愈（缺片 %v，含 %d 校验片）", g.MissingParts, g.ParityCount)
				} else if !g.Complete {
					status = fmt.Sprintf("缺片 %v / 重复 %v", g.MissingParts, g.DupParts)
				} else if g.LegacyFormat {
					status = "完整（旧格式，建议核验哈希）"
				} else if g.HasManifest && g.ParityCount > 0 {
					status = fmt.Sprintf("完整（含 %d RS 纠删片 + 清单）", g.ParityCount)
				} else if g.HasManifest {
					status = "完整（含 SHA-256 清单）"
				}
				lvAddRow(a.lvRestore, int32(i), g.SuggestedName, countStr, config.FormatBytes(g.TotalBytes), status)
			}
			if len(groups) == 1 {
				setWindowText(a.editRsBase, groups[0].SuggestedName)
			}
		})
	}()
}

func (a *App) onStartRestore() {
	if a.isTaskActive() {
		msgBox(a.hwnd, "Rclone Relay", "已有任务正在运行，请等待完成或先取消当前任务。", mbOK|mbIconInfo)
		return
	}
	p := a.collectProfileFromUI()
	rem := a.selectedRemoteName(a.cmbRsRemote)
	rpath := strings.TrimSpace(getWindowText(a.editRsPath))
	dest, err := config.Destination(rem, rpath)
	if err != nil {
		msgBox(a.hwnd, "参数不完整", err.Error(), mbOK|mbIconWarning)
		return
	}
	outPath := strings.TrimSpace(getWindowText(a.editRsOut))
	if outPath == "" {
		msgBox(a.hwnd, "参数不完整", "请指定本地保存路径。", mbOK|mbIconWarning)
		return
	}
	client, err := a.resolvedClient(p)
	if err != nil {
		msgBox(a.hwnd, "rclone 初始化失败", err.Error(), mbOK|mbIconError)
		return
	}

	baseName := strings.TrimSpace(getWindowText(a.editRsBase))
	expMD5 := strings.TrimSpace(getWindowText(a.editRsMD5))

	ctx, cancel := context.WithCancel(context.Background())
	a.taskMu.Lock()
	a.taskActive = true
	a.taskKind = "restore"
	a.cancelFn = cancel
	a.taskMu.Unlock()
	a.syncSliceInputs()

	go func() {
		defer func() {
			cancel()
			a.taskMu.Lock()
			a.taskActive = false
			a.taskKind = ""
			a.cancelFn = nil
			a.taskMu.Unlock()
			a.postUI(func() { a.syncSliceInputs() })
		}()

		_, _ = engine.Restore(ctx, client, engine.RestoreRequest{
			TaskID:      fmt.Sprintf("rs-%d", time.Now().Unix()),
			RemoteDir:   dest,
			BaseName:    baseName,
			OutputPath:  outPath,
			ExpectedMD5: expMD5,
			StallSec:    p.Transfer.StallSeconds,
		}, func(snap engine.ProgressSnapshot) {
			a.postUI(func() { a.renderSnapshot(snap) })
		})
	}()
}

func (a *App) onCancelTask() {
	a.taskMu.Lock()
	fn := a.cancelFn
	a.taskMu.Unlock()
	if fn != nil {
		fn()
		a.appendLog("[操作] 已发送取消信号，正在中止当前传输任务…")
	}
}

func (a *App) onRunDoctor() {
	p := a.collectProfileFromUI()
	gw, err := gateway.New(p.Gateway, a.baseDir)
	if err != nil {
		msgBox(a.hwnd, "网关配置错误", err.Error(), mbOK|mbIconError)
		return
	}
	enableWin(a.btnRunDoctor, false)
	lvClear(a.lvDoctor)
	lvAddRow(a.lvDoctor, 0, "正在运行环境自检…", "执行中", "请稍候")

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		rep := engine.RunDoctor(ctx, p, gw, a.baseDir)
		a.postUI(func() {
			enableWin(a.btnRunDoctor, true)
			lvClear(a.lvDoctor)
			for i, c := range rep.Checks {
				st := "通过"
				switch c.Status {
				case "warn":
					st = "提示"
				case "fail":
					st = "失败"
				case "skip":
					st = "跳过"
				}
				lvAddRow(a.lvDoctor, int32(i), c.Name, st, c.Detail)
			}
		})
	}()
}

func (a *App) onCleanup(dryRun bool) {
	if !dryRun {
		if msgBox(a.hwnd, "确认清理运行期痕迹", "将清理当前工作目录下的 logs 与 .cache 运行期残留文件。\n绝不会删除 rclone.conf 或用户源文件。\n\n确认继续？", mbYesNo|mbIconWarning) != idYes {
			return
		}
	}
	rep := engine.RunCleanup(a.logDir, a.cacheDir, dryRun)
	var lines []string
	if dryRun {
		lines = append(lines, fmt.Sprintf("预览结果：发现 %d 个可清理文件", len(rep.Found)))
		for _, f := range rep.Found {
			lines = append(lines, "  · "+f)
		}
	} else {
		lines = append(lines, fmt.Sprintf("清理完成：已删除 %d / %d 个文件", len(rep.Removed), len(rep.Found)))
		for _, f := range rep.Failed {
			lines = append(lines, "  ! 删除失败: "+f)
		}
	}
	for _, n := range rep.Notes {
		lines = append(lines, "说明："+n)
	}
	setWindowText(a.editCleanOut, strings.Join(lines, "\r\n"))
}

func (a *App) onApplySettings(saveFile bool) {
	if err := a.validateNumericInputs(); err != nil {
		msgBox(a.hwnd, "配置校验失败", err.Error(), mbOK|mbIconWarning)
		return
	}
	p := a.collectProfileFromUI()
	if err := p.Validate(); err != nil {
		msgBox(a.hwnd, "配置校验失败", err.Error(), mbOK|mbIconWarning)
		return
	}
	gw, err := gateway.New(p.Gateway, a.baseDir)
	if err != nil {
		msgBox(a.hwnd, "网关配置错误", err.Error(), mbOK|mbIconError)
		return
	}
	a.profile = p
	a.gw = gw
	cfgPath := config.DiscoverRcloneConfig(p.Rclone.ConfigPath, a.baseDir)
	if cfgPath != "" {
		loadedPath, _, _ := rclone.ActiveSession().Info()
		if !rclone.SamePath(loadedPath, cfgPath) {
			a.loadRcloneConfigInteractive(cfgPath, false)
		}
	}
	a.remotes = rclone.ActiveSession().Remotes()
	a.applyProfileToUI(a.profile)
	a.pollGatewayAsync()

	if saveFile {
		target := filepath.Join(a.profilesDir, "active.local.json")
		if err := config.SaveProfile(target, p); err != nil {
			msgBox(a.hwnd, "保存预设失败", err.Error(), mbOK|mbIconError)
			return
		}
		a.profiles, _ = config.ListProfiles(a.profilesDir)
		a.populatePresets()
		a.appendLog("[配置] 已保存本地预设: " + target)
		msgBox(a.hwnd, "保存成功", "已保存到本地预设（已被 .gitignore 忽略）：\n"+target, mbOK|mbIconInfo)
	} else {
		a.appendLog("[配置] 新配置已应用到当前会话。")
		msgBox(a.hwnd, "应用成功", "配置已应用到当前会话。", mbOK|mbIconInfo)
	}
}

func (a *App) onStartGateway() {
	gw := a.gw
	enableWin(a.btnStartGw, false)
	a.appendLog("[网关] 正在启动 " + gw.Name() + "…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		err := gw.Start(ctx)
		st := gw.Status(ctx)
		a.postUI(func() {
			enableWin(a.btnStartGw, true)
			a.gwStatus = st
			showWin(a.btnStartGw, st.Enabled && !st.Online && st.CanStart && !a.isTaskActive())
			_, _, _ = procInvalidateRect.Call(a.hwnd, uintptr(unsafe.Pointer(&a.rcHeader)), 0)
			if err != nil {
				msgBox(a.hwnd, "启动网关失败", err.Error(), mbOK|mbIconError)
			} else {
				a.appendLog("[网关] " + st.Name + " 已就绪: " + st.Detail)
			}
		})
	}()
}

func (a *App) handleCommand(wParam, lParam uintptr) {
	if a.suppressEvt {
		return
	}
	id := uintptr(loword(wParam))
	code := hiword(wParam)

	if code == bnClicked {
		if hi, ok := a.helpMap[id]; ok {
			msgBox(a.hwnd, hi.Title, hi.Text, mbOK|mbIconInfo)
			return
		}
	}

	switch id {
	case idTabUpload:
		if code == bnClicked {
			a.switchTab(0)
		}
	case idTabRestore:
		if code == bnClicked {
			a.switchTab(1)
		}
	case idTabDoctor:
		if code == bnClicked {
			a.switchTab(2)
		}
	case idTabSettings:
		if code == bnClicked {
			a.switchTab(3)
		}
	case idBtnThemeToggle:
		if code == bnClicked {
			a.toggleTheme()
		}
	case idBtnStartGw:
		if code == bnClicked {
			a.onStartGateway()
		}
	case idCmbPreset:
		if code == cbnSelChange {
			idx := comboGetSel(a.cmbPreset)
			if idx >= 0 && idx < len(a.profiles) {
				hit := a.profiles[idx]
				gw, err := gateway.New(hit.Profile.Gateway, a.baseDir)
				if err == nil {
					a.gw = gw
					if hit.Profile.Rclone.ConfigPath != "" {
						cfgPath := config.DiscoverRcloneConfig(hit.Profile.Rclone.ConfigPath, a.baseDir)
						if cfgPath != "" {
							a.loadRcloneConfigInteractive(cfgPath, false)
						}
					} else if curCfg, _, _ := rclone.ActiveSession().Info(); curCfg != "" {
						hit.Profile.Rclone.ConfigPath = curCfg
					}
					a.remotes = rclone.ActiveSession().Remotes()
					a.applyProfileToUI(hit.Profile)
					a.pollGatewayAsync()
					a.appendLog("[预设] 已切换预设: " + hit.Name)
				}
			}
		}
	case idBtnBrowseSrc:
		if code == bnClicked {
			if p := openFileDialogWin32(a.hwnd, "选择要加密上传的文件", "所有文件 (*.*)|*.*|归档与镜像 (*.tar;*.zip;*.7z;*.img;*.iso)|*.tar;*.zip;*.7z;*.img;*.iso"); p != "" {
				setWindowText(a.editSrc, p)
				a.updatePlanPreview()
			}
		}
	case idEditSrcPath, idEditThreshNum, idEditSliceNum, idEditParity, idEditTransfers, idEditCfgHardMax:
		if code == enChange {
			a.updatePlanPreview()
		}
	case idCmbThreshUnit, idCmbSliceUnit:
		if code == cbnSelChange {
			a.updatePlanPreview()
		}
	case idRadAuto, idRadAlways, idRadNever:
		if code == bnClicked {
			a.syncSliceInputs()
			a.updatePlanPreview()
		}
	case idBtnStartUpload:
		if code == bnClicked {
			a.onStartUpload()
		}
	case idBtnCancelUpload, idBtnCancelRestore:
		if code == bnClicked {
			a.onCancelTask()
		}
	case idBtnScanRestore:
		if code == bnClicked {
			a.onScanRestore()
		}
	case idBtnBrowseOut:
		if code == bnClicked {
			defName := strings.TrimSpace(getWindowText(a.editRsBase))
			for _, g := range a.restoreGroups {
				if (g.SuggestedName == defName || g.BaseName == defName) && g.SuggestedName != "" {
					defName = g.SuggestedName
					break
				}
			}
			if p := saveFileDialogWin32(a.hwnd, "选择流式还原保存位置", "所有文件 (*.*)|*.*", defName); p != "" {
				setWindowText(a.editRsOut, p)
			}
		}
	case idBtnStartRestore:
		if code == bnClicked {
			a.onStartRestore()
		}
	case idBtnRunDoctor:
		if code == bnClicked {
			a.onRunDoctor()
		}
	case idBtnCleanPreview:
		if code == bnClicked {
			a.onCleanup(true)
		}
	case idBtnCleanExec:
		if code == bnClicked {
			a.onCleanup(false)
		}
	case idBtnExportEncConf:
		if code == bnClicked {
			a.onExportEncryptedConf()
		}
	case idBtnBrowseConf:
		if code == bnClicked {
			if p := openFileDialogWin32(a.hwnd, "选择 rclone.conf 配置文件（支持明文或密码加密）", "rclone 配置 (*.conf)|*.conf|所有文件 (*.*)|*.*"); p != "" {
				a.loadRcloneConfigInteractive(p, false)
			}
		}
	case idBtnRescanRemotes:
		if code == bnClicked {
			cfgPath := config.DiscoverRcloneConfig(strings.TrimSpace(getWindowText(a.editCfgConf)), a.baseDir)
			if cfgPath == "" {
				msgBox(a.hwnd, "未找到配置", "未能发现 rclone.conf，可直接拖入配置文件到窗口，或点击「浏览…」。", mbOK|mbIconWarning)
				return
			}
			if a.loadRcloneConfigInteractive(cfgPath, false) {
				msgBox(a.hwnd, "扫描完成", fmt.Sprintf("已从 %s 载入 %d 个远端。", cfgPath, len(a.remotes)), mbOK|mbIconInfo)
			}
		}
	case idCmbGwType:
		if code == cbnSelChange {
			a.syncGatewayInputs()
		}
	case idBtnApplySettings:
		if code == bnClicked {
			a.onApplySettings(false)
		}
	case idBtnSaveProfile:
		if code == bnClicked {
			a.onApplySettings(true)
		}
	}
}

func (a *App) handleNotify(lParam uintptr) {
	hdr := (*nmhdr)(ptrFromWin32(lParam))
	if hdr.IDFrom == idLvRestore && (hdr.Code == nmClick || hdr.Code == nmDblClk || hdr.Code == lvnItemChanged) {
		idx := lvGetSelected(a.lvRestore)
		if idx >= 0 && idx < len(a.restoreGroups) {
			g := a.restoreGroups[idx]
			setWindowText(a.editRsBase, g.SuggestedName)
			if strings.TrimSpace(getWindowText(a.editRsOut)) == "" {
				setCueBanner(a.editRsOut, "建议文件名: "+g.SuggestedName)
			}
		}
	}
}
