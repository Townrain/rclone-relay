//go:build windows

package nativeui

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unsafe"

	"rclone-relay/internal/config"
	"rclone-relay/internal/engine"
	"rclone-relay/internal/rclone"
)

func (a *App) createChild(className, text string, style, exStyle uint32, id uintptr, tab int) uintptr {
	h, _, _ := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(utf16Ptr(className))),
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(wsChild|wsVisible|style),
		0, 0, 10, 10,
		a.hwnd, id, a.hInst, 0,
	)
	setFont(h, a.res.fontUI)
	if tab >= 0 && tab < 4 {
		a.tabCtrls[tab] = append(a.tabCtrls[tab], h)
	}
	return h
}

func (a *App) addLabel(text string, tab int, muted bool) uintptr {
	h := a.createChild("STATIC", text, ssLeft|ssCenterImage|ssEndEllipsis, 0, 0, tab)
	a.cardLabels[h] = true
	if muted {
		a.mutedLbls[h] = true
		setFont(h, a.res.fontSmall)
	}
	return h
}

func (a *App) addEdit(id uintptr, tab int, cue string, extra uint32) uintptr {
	h := a.createChild("EDIT", "", wsTabStop|esLeft|esAutoHScroll|extra, wsExClientEdge, id, tab)
	if cue != "" {
		setCueBanner(h, cue)
	}
	a.editCtrls[h] = true
	return h
}

func (a *App) addCombo(id uintptr, tab int, items ...string) uintptr {
	h := a.createChild("COMBOBOX", "", wsTabStop|cbsDropDownList|cbsHasStrings|wsVScroll, 0, id, tab)
	for _, it := range items {
		comboAdd(h, it)
	}
	if len(items) > 0 {
		comboSetSel(h, 0)
	}
	a.editCtrls[h] = true
	a.comboCtrls[h] = true
	return h
}

func (a *App) addOwnerButton(id uintptr, text string, tab int, variant btnVariant) uintptr {
	style := uint32(wsTabStop | bsOwnerDraw)
	if variant == btnHelp {
		style = bsOwnerDraw
	}
	h := a.createChild("BUTTON", text, style, 0, id, tab)
	a.btnMeta[h] = variant
	if variant == btnPrimary || variant == btnTab {
		setFont(h, a.res.fontBold)
	} else if variant == btnHelp {
		setFont(h, a.res.fontSmallBold)
	}
	return h
}

func (a *App) addHelpBadge(id uintptr, tab int, title, detail string) uintptr {
	h := a.addOwnerButton(id, "?", tab, btnHelp)
	a.helpHwnds[h] = true
	a.helpMap[id] = helpInfo{Title: title, Text: detail}
	addControlTooltip(a.tooltipHwnd, a.hwnd, h, title+"\r\n"+detail)
	return h
}

func (a *App) addCheck(id uintptr, text string, tab int, radio bool, groupStart bool) uintptr {
	st := uint32(wsTabStop | bsAutoCheckBox)
	if radio {
		st = wsTabStop | bsAutoRadioBtn
		if groupStart {
			st |= wsGroup
		}
	}
	h := a.createChild("BUTTON", text, st, 0, id, tab)
	a.cardLabels[h] = true
	a.checkCtrls[h] = true
	return h
}

func (a *App) createControls() {
	// Header tab buttons & actions (tab = -1 => always visible)
	tabNames := [4]string{"上传", "分卷还原", "自检清理", "配置网关"}
	tabIDs := [4]uintptr{idTabUpload, idTabRestore, idTabDoctor, idTabSettings}
	for i := 0; i < 4; i++ {
		a.tabButtons[i] = a.addOwnerButton(tabIDs[i], tabNames[i], -1, btnTab)
	}
	a.btnStartGw = a.addOwnerButton(idBtnStartGw, "启动网关", -1, btnCompact)
	showWin(a.btnStartGw, false)
	a.btnTheme = a.addOwnerButton(idBtnThemeToggle, "深色", -1, btnCompact)

	// ===== TAB 0: 上传 =====
	a.lblPreset = a.addLabel("预设方案", 0, false)
	a.hlpPreset = a.addHelpBadge(idHelpPreset, 0, "预设方案说明",
		"一键切换整套远端、分片阈值、每片大小与前置网关参数。\r\n可在「配置网关」保存私有预设 active.local.json（已被 .gitignore 忽略，不会泄露个人路径）。")
	a.cmbPreset = a.addCombo(idCmbPreset, 0)

	a.lblSrc = a.addLabel("本地源文件", 0, false)
	a.hlpSrc = a.addHelpBadge(idHelpSrc, 0, "本地源文件（零临时盘流式读取）",
		"支持任意大体积单文件（如归档包、镜像文件等），可直接从资源管理器拖入窗口。\r\n上传全程通过偏移流直接读取源文件并推送给内置 rclone 引擎，不在 C 盘或 %TEMP% 产生临时分卷文件。")
	a.editSrc = a.addEdit(idEditSrcPath, 0, `点击右侧浏览，或直接拖拽文件到窗口（如 D:\backup\archive.tar）`, 0)
	a.btnBrowseSrc = a.addOwnerButton(idBtnBrowseSrc, "浏览文件…", 0, btnSecondary)

	a.lblPlanPreview = a.addLabel("未选择文件。选定文件、拖拽文件或调整分片数字后，这里会实时显示分片计划。", 0, true)
	setFont(a.lblPlanPreview, a.res.fontBold)

	a.lblRemote = a.addLabel("目标远端", 0, false)
	a.hlpRemote = a.addHelpBadge(idHelpRemote, 0, "目标远端（自动解析 rclone.conf）",
		"自动读取 rclone.conf 中的所有远端并解析包装链（推荐 mycrypt -> mywebdav，亦兼容已有 chunker 远端）。\r\n指向 crypt 远端时，原始文件会在本机端到端加密后再上传云端，避免明文裸奔。")
	a.cmbRemote = a.addCombo(idCmbRemote, 0)
	a.lblRemotePath = a.addLabel("远端目录路径", 0, false)
	a.hlpRemotePath = a.addHelpBadge(idHelpRemotePath, 0, "远端目录路径（禁止根目录）",
		"填写网盘内的目标子目录名称（例如 backups 或 backups/laptop）。\r\n为防误覆盖网盘根目录文件，程序强制要求指定至少一级子目录。")
	a.editRemotePath = a.addEdit(idEditRemotePath, 0, "例如 backups 或 backups/laptop", 0)

	a.lblSliceMode = a.addLabel("分片策略", 0, false)
	a.hlpSliceMode = a.addHelpBadge(idHelpSliceMode, 0, "三种分片策略说明",
		"· 自动按阈值：文件大于「自动分片阈值」时流式分卷（.part001ofNNN...），否则整文件直传。\r\n· 强制分片：无论文件大小均按「每片大小」切分，适合测试或强制启用片级断点续传。\r\n· 禁用分片（直传）：整文件直接上传，适合无单文件上限的对象存储（S3/R2 等）。")
	a.radAuto = a.addCheck(idRadAuto, "自动按阈值分片", 0, true, true)
	a.radAlways = a.addCheck(idRadAlways, "强制分片", 0, true, false)
	a.radNever = a.addCheck(idRadNever, "禁用分片（直传）", 0, true, false)

	a.lblThresh = a.addLabel("自动分片阈值", 0, false)
	a.hlpThresh = a.addHelpBadge(idHelpThresh, 0, "自动分片阈值（填 0 关闭）",
		"仅在「自动按阈值」模式下生效：当源文件体积严格大于该阈值时自动切分上传。\r\n例如部分 WebDAV 网关单对象上限为 8 GB，建议阈值设为 8 GB；填 0 表示关闭自动分片。")
	a.editThresh = a.addEdit(idEditThreshNum, 0, "8", 0)
	a.cmbThresh = a.addCombo(idCmbThreshUnit, 0, "GB", "MB")

	a.lblSliceSz = a.addLabel("每片大小", 0, false)
	a.hlpSliceSz = a.addHelpBadge(idHelpSliceSz, 0, "每片大小（自由输入数字与单位）",
		"流式分卷时每个 .partNNNofMMM 分片的体积，支持任意小数或整数（如 7 GB、512 MB）。\r\n应小于目标网盘单文件上限并预留加密/分块开销余量（如 8 GB 上限建议设为 7 GB）。")
	a.editSlice = a.addEdit(idEditSliceNum, 0, "7", 0)
	a.cmbSlice = a.addCombo(idCmbSliceUnit, 0, "GB", "MB")

	a.lblBw = a.addLabel("限速 --bwlimit", 0, false)
	a.hlpBw = a.addHelpBadge(idHelpBw, 0, "带宽限速 --bwlimit（填 0 不限）",
		"限制上传与还原时的网络带宽（例如 20 MB/s 或 500 KB/s）。\r\n在多人共享的公用高带宽机器上建议按需限速，避免占满上行带宽；填 0 表示全速传输。")
	a.editBw = a.addEdit(idEditBwNum, 0, "0", 0)
	a.cmbBw = a.addCombo(idCmbBwUnit, 0, "MB/s", "KB/s")

	a.lblTransfers = a.addLabel("直传并发数", 0, false)
	a.hlpTransfers = a.addHelpBadge(idHelpTransfers, 0, "直传并发数（--transfers）",
		"仅在直传模式下生效（范围 1~32），控制并发传输流数。\r\n流式分卷模式按片顺序推送以保证稳定性；弱 WebDAV 或高延迟线路建议保持 2~4。")
	a.editTransfers = a.addEdit(idEditTransfers, 0, "3", 0)

	a.lblParity = a.addLabel("纠删冗余片", 0, false)
	a.hlpParity = a.addHelpBadge(idHelpParity, 0, "Reed-Solomon 纠删自愈冗余片（0 关闭）",
		"仅分片模式下生效（0~32）。设为 P 后，除原样上传 K 个数据分片外（不破坏零锁定，仍可用 cat/copy 拼回），\r\n还会零临时盘流式生成 P 个 RS 校验片与 2 KB 清单。云端丢失或静默损坏任意 <= P 片时，还原可自动无损自愈！")
	a.editParity = a.addEdit(idEditParity, 0, "0", 0)

	a.lblVerify = a.addLabel("校验档位", 0, false)
	a.hlpVerify = a.addHelpBadge(idHelpVerify, 0, "四档校验说明（含限流网盘专用抽检）",
		"· 完整校验：优先核对远端 MD5；若无原生 MD5（如 crypt/WebDAV），则流式全量回读核对 SHA-256。\r\n· 抽检校验（省流量推荐）：精确探测大小 + 利用 HTTP Range 只回读首尾各 1 MiB 及随机 2 处 1 MiB（共约 4 MiB），省 99.9% 下行流量。\r\n· 快速校验：直接探测云端单对象大小（绕过目录缓存）。\r\n· 不校验：跳过校验，仅适合调试。")
	a.cmbVerify = a.addCombo(idCmbVerifyMode, 0,
		"完整校验（MD5 / 流式全量回读）",
		"抽检校验（首尾+随机 Range，省流量）",
		"快速校验（精确探测对象大小）",
		"不校验（仅测试）")

	a.chkResume = a.addCheck(idChkResume, "启用片级断点续传", 0, false, false)
	a.hlpResume = a.addHelpBadge(idHelpResume, 0, "片级断点续传说明",
		"上传中断后重跑同一分片方案时，自动检查云端已有分片：\r\n· 完整/抽检模式下实时核验远端哈希或首尾+随机 Range 抽检（绝不盲信未校验回执），损坏或大小不符自动重传。\r\n· 配合远端 .relay.json 清单支持跨机续传；检测到云端残留不同总片数或不同纠删方案的旧片时会主动拦截防混拼。")
	a.chkDeleteLocal = a.addCheck(idChkDeleteLocal, "校验通过后删除本地源文件", 0, false, false)
	a.hlpDeleteLocal = a.addHelpBadge(idHelpDeleteLocal, 0, "安全删源闸门说明",
		"默认关闭。勾选后仅在全部上传且校验 100% 通过后才执行单文件删除，并强制经过安全闸门检查：\r\n拒绝删除系统盘/根目录、符号链接或挂载点（ReparsePoint）、目录以及本程序目录。校验失败绝不删源。")

	a.btnStartUpload = a.addOwnerButton(idBtnStartUpload, "开始加密上传", 0, btnPrimary)
	a.btnCancelUpload = a.addOwnerButton(idBtnCancelUpload, "取消任务", 0, btnDanger)
	enableWin(a.btnCancelUpload, false)

	// ===== TAB 1: 分卷还原 =====
	a.lblRsRemote = a.addLabel("云端远端", 1, false)
	a.cmbRsRemote = a.addCombo(idCmbRestoreRemote, 1)
	a.lblRsPath = a.addLabel("云端目录路径", 1, false)
	a.hlpRsScan = a.addHelpBadge(idHelpRsScan, 1, "分卷扫描与缺片拦截（含尾部缺片检测）",
		"扫描云端目录中的 *.part001ofNNN（兼容旧 *.part001）分卷组，按完整文件名分组，严格检查片号连续性、尾部缺片及分片方案冲突。\r\n不完整或方案冲突的分卷组会被直接拦截；单击完整行可自动填入文件名。")
	a.editRsPath = a.addEdit(idEditRestorePath, 1, "例如 backups", 0)
	a.btnScanRestore = a.addOwnerButton(idBtnScanRestore, "扫描分卷", 1, btnSecondary)

	a.lvRestore = a.createChild("SysListView32", "", wsTabStop|wsBorder|lvsReport|lvsSingleSel|lvsShowSelAlways, 0, idLvRestore, 1)
	lvSetExtStyle(a.lvRestore, lvsExFullRowSel|lvsExGridLines|lvsExDoubleBuf)
	lvInsertColumn(a.lvRestore, 0, "原文件名", a.res.s(280))
	lvInsertColumn(a.lvRestore, 1, "片数", a.res.s(70))
	lvInsertColumn(a.lvRestore, 2, "总大小", a.res.s(120))
	lvInsertColumn(a.lvRestore, 3, "完整性状态（单击行自动填入）", a.res.s(280))

	a.lblRsBase = a.addLabel("原文件名 / 基名", 1, false)
	a.hlpRsBase = a.addHelpBadge(idHelpRsBase, 1, "原文件名 / 基名说明",
		"可填写完整原文件名（如 archive.tar，推荐，避免同基名不同扩展名混淆）或唯一基名（如 archive）。\r\n若目录内仅有一组分卷可留空自动识别，或直接在上方分卷列表单击选用。")
	a.editRsBase = a.addEdit(idEditRestoreBase, 1, "例如 archive.tar（单组时可留空）", 0)

	a.lblRsOut = a.addLabel("本地保存路径", 1, false)
	a.hlpRsOut = a.addHelpBadge(idHelpRsOut, 1, "零临时盘流式还原说明",
		"通过内置引擎逐片流式直写到本地 .assembling 临时文件，全部校验通过后原子重命名为目标文件。\r\n不占用双倍磁盘空间，也不经过 C 盘 %TEMP%。")
	a.editRsOut = a.addEdit(idEditRestoreOut, 1, `例如 D:\restore\archive.tar`, 0)
	a.btnBrowseOut = a.addOwnerButton(idBtnBrowseOut, "选择位置…", 1, btnSecondary)

	a.lblRsMD5 = a.addLabel("期望 MD5 / SHA-256（可选）", 1, false)
	a.hlpRsMD5 = a.addHelpBadge(idHelpRsMD5, 1, "期望完整性校验（MD5 / SHA-256）",
		"可填入回执（logs/receipts/*.receipt.json）中的 32 位 MD5 或 64 位 SHA-256，程序会自动识别长度。\r\n若云端目录中存在 .relay.json 清单，留空也会自动按清单核验每片及整文件 SHA-256，发现缺片或坏片自动触发 RS 纠删自愈。")
	a.editRsMD5 = a.addEdit(idEditRestoreMD5, 1, "32 位 MD5 或 64 位 SHA-256（留空自动核验清单）", 0)

	a.btnStartRestore = a.addOwnerButton(idBtnStartRestore, "开始流式还原", 1, btnPrimary)
	a.btnCancelRestore = a.addOwnerButton(idBtnCancelRestore, "取消还原", 1, btnDanger)
	enableWin(a.btnCancelRestore, false)

	// ===== TAB 2: 自检清理 =====
	a.btnRunDoctor = a.addOwnerButton(idBtnRunDoctor, "运行环境与远端自检", 2, btnPrimary)
	a.hlpDoctor = a.addHelpBadge(idHelpDoctor, 2, "环境与远端自检说明",
		"一键检查：Windows 进程完整性级别、内置 rclone 引擎版本、rclone.conf 远端定义、前置网关在线状态、\r\n目标云端目录的真实写入/删除探针，以及（若配置了底层远端）孤儿分片空间差值体检。")
	a.lvDoctor = a.createChild("SysListView32", "", wsTabStop|wsBorder|lvsReport|lvsSingleSel, 0, idLvDoctor, 2)
	lvSetExtStyle(a.lvDoctor, lvsExFullRowSel|lvsExGridLines|lvsExDoubleBuf)
	lvInsertColumn(a.lvDoctor, 0, "检查项", a.res.s(175))
	lvInsertColumn(a.lvDoctor, 1, "状态", a.res.s(72))
	lvInsertColumn(a.lvDoctor, 2, "详细说明", a.res.s(540))

	a.lblCleanTitle = a.addLabel("公用机离场清痕", 2, false)
	a.hlpCleanup = a.addHelpBadge(idHelpCleanup, 2, "公用机离场清痕说明",
		"专为公用/临时主机使用后离场设计：仅清理工作目录中运行期产生的 logs/ 日志回执、.cache/ 临时缓存及临时目录中的 rclone-relay-* 文件。\r\n绝不会删除 rclone.conf 密钥或您的原始文件；建议先点击「预览待清理文件」确认。")
	a.btnCleanPreview = a.addOwnerButton(idBtnCleanPreview, "预览待清理文件", 2, btnSecondary)
	a.btnCleanExec = a.addOwnerButton(idBtnCleanExec, "立即清理运行期痕迹", 2, btnDanger)
	a.editCleanOut = a.createChild("EDIT", "点击「预览待清理文件」查看当前工作目录中的日志与缓存残留。", wsTabStop|wsVScroll|esMultiline|esAutoVScroll|esReadOnly, wsExClientEdge, idEditCleanOut, 2)
	setFont(a.editCleanOut, a.res.fontMono)

	// ===== TAB 3: 配置网关 =====
	a.lblEngineInfo = a.addLabel("内置引擎："+rclone.EmbeddedVersion()+" · 零外部依赖，支持拖入 rclone.conf 自动识别", 3, false)
	setFont(a.lblEngineInfo, a.res.fontBold)
	a.btnExportEncConf = a.addOwnerButton(idBtnExportEncConf, "加密导出 rclone.conf…", 3, btnSecondary)

	a.lblCfgConf = a.addLabel("rclone.conf 路径", 3, false)
	a.hlpCfgConf = a.addHelpBadge(idHelpCfgConf, 3, "外置/U 盘密钥与拖拽识别说明",
		"直接把 rclone.conf 拖入窗口或拖到 RcloneRelay.exe 图标上即可自动识别加载！\r\n同时支持明文与官方 rclone 密码加密版（RCLONE_ENCRYPT_V0，纯内存解锁不写盘）。\r\n注意：因不回写磁盘，OneDrive 等使用轮换刷新令牌的 OAuth2 远端在退出后不会保存新令牌。")
	a.editCfgConf = a.addEdit(idEditCfgConf, 3, `可直接拖入 rclone.conf，或指定 U 盘路径（如 E:\keys\rclone.conf）`, 0)
	a.btnBrowseConf = a.addOwnerButton(idBtnBrowseConf, "浏览…", 3, btnSecondary)
	a.btnRescanRemotes = a.addOwnerButton(idBtnRescanRemotes, "重扫远端", 3, btnSecondary)

	a.lblCfgHardMax = a.addLabel("分片硬上限", 3, false)
	a.hlpCfgHardMax = a.addHelpBadge(idHelpCfgHardMax, 3, "分片硬上限保护（0 表示不限）",
		"用于约束单文件体积上限（如部分 WebDAV 网关限制为 8G；直连 S3/R2 填 0 表示不限）。\r\n设置后如果「每片大小」超过该上限，上传前会直接拦截提示，避免传到一半才失败。")
	a.editCfgHardMax = a.addEdit(idEditCfgHardMax, 3, "0 表示不限，如 8G", 0)
	a.lblCfgChunkCheck = a.addLabel("孤儿分片对比底层远端（可选）", 3, false)
	a.hlpCfgChunk = a.addHelpBadge(idHelpCfgChunk, 3, "孤儿分片对比体检说明",
		"若使用了 chunker 包装层，可在此填入其下一层远端名（如 mycrypt）。\r\n运行「自检」时会对比逻辑层与底层总占用差值，超过 100 MB 即告警提示是否存在异常中断残留碎片；留空跳过。")
	a.editCfgChunkCheck = a.addEdit(idEditCfgChunkCheck, 3, "如 mycrypt（留空不检）", 0)

	a.lblCfgRetries = a.addLabel("重试次数", 3, false)
	a.hlpCfgRetry = a.addHelpBadge(idHelpCfgRetry, 3, "网络容错与停滞判定参数",
		"· 重试次数 / 底层重试：对应 rclone --retries 与 --low-level-retries，应对公网抖动。\r\n· 传输超时 / 连接超时：单次 IO 空闲及等待响应头超时秒数（直连建议 600 秒；经 OpenList 网关缓存上传大分片时需等待网盘落盘，建议 3600 秒）。\r\n· 停滞判定：连续超过该秒数无新字节推进时，状态栏提示「等待中」。")
	a.editCfgRetries = a.addEdit(idEditCfgRetries, 3, "10", 0)
	a.lblCfgLowRetries = a.addLabel("底层重试", 3, false)
	a.editCfgLowRetries = a.addEdit(idEditCfgLowRetries, 3, "20", 0)
	a.lblCfgTimeout = a.addLabel("传输超时(秒)", 3, false)
	a.editCfgTimeout = a.addEdit(idEditCfgTimeout, 3, "600", 0)
	a.lblCfgConTimeout = a.addLabel("连接超时(秒)", 3, false)
	a.editCfgConTimeout = a.addEdit(idEditCfgConTimeout, 3, "60", 0)
	a.lblCfgStall = a.addLabel("停滞判定(秒)", 3, false)
	a.editCfgStall = a.addEdit(idEditCfgStall, 3, "20", 0)

	a.lblGwType = a.addLabel("前置网关模式", 3, false)
	a.hlpGwType = a.addHelpBadge(idHelpGwType, 3, "可插拔前置网关（已解耦 OpenList）",
		"· 无网关直连 (none)：完全不依赖 OpenList，直连 S3 / R2 / SFTP / 普通 WebDAV 等所有 rclone 远端。\r\n· OpenList / 通用 HTTP 网关：上传前自动探活指定端口，支持一键拉起本地网关进程。")
	a.cmbGwType = a.addCombo(idCmbGwType, 3, "无网关直连 (none)", "OpenList 本地网关 (openlist)", "通用 HTTP 网关 (http)")
	a.lblGwHost = a.addLabel("网关主机", 3, false)
	a.editGwHost = a.addEdit(idEditGwHost, 3, "127.0.0.1", 0)
	a.lblGwPort = a.addLabel("端口", 3, false)
	a.editGwPort = a.addEdit(idEditGwPort, 3, "5244", 0)
	a.lblGwHealth = a.addLabel("探活路径", 3, false)
	a.editGwHealth = a.addEdit(idEditGwHealth, 3, "/ping", 0)

	a.lblGwStartCmd = a.addLabel("网关启动命令（可选）", 3, false)
	a.editGwStartCmd = a.addEdit(idEditGwStartCmd, 3, `例如 OpenList\openlist.exe`, 0)
	a.lblGwWorkDir = a.addLabel("网关工作目录（可选）", 3, false)
	a.editGwWorkDir = a.addEdit(idEditGwWorkDir, 3, "例如 OpenList", 0)

	a.btnApplySettings = a.addOwnerButton(idBtnApplySettings, "应用到当前会话", 3, btnPrimary)
	a.btnSaveProfile = a.addOwnerButton(idBtnSaveProfile, "保存为本地预设 (active.local.json)", 3, btnSecondary)

	// ===== Docked Bottom Telemetry Log Box (tab = -1 => always visible) =====
	a.editLogs = a.createChild("EDIT", "", wsTabStop|wsVScroll|esMultiline|esAutoVScroll|esReadOnly, wsExClientEdge, idEditLogs, -1)
	setFont(a.editLogs, a.res.fontMono)

	a.applyListViewTheme()
}

func (a *App) applyListViewTheme() {
	lvSetColors(a.lvRestore, a.res.pal.InputBg, a.res.pal.Text)
	lvSetColors(a.lvDoctor, a.res.pal.InputBg, a.res.pal.Text)
	if a.res.pal.Dark {
		setWindowTheme(a.lvRestore, "DarkMode_Explorer", "<nil>")
		setWindowTheme(a.lvDoctor, "DarkMode_Explorer", "<nil>")
		setWindowTheme(a.editLogs, "DarkMode_Explorer", "<nil>")
		setWindowTheme(a.editCleanOut, "DarkMode_Explorer", "<nil>")
		for h := range a.comboCtrls {
			setWindowTheme(h, "DarkMode_CFD", "<nil>")
		}
		for h := range a.checkCtrls {
			setWindowTheme(h, "", "")
		}
	} else {
		setWindowTheme(a.lvRestore, "Explorer", "<nil>")
		setWindowTheme(a.lvDoctor, "Explorer", "<nil>")
		setWindowTheme(a.editLogs, "Explorer", "<nil>")
		setWindowTheme(a.editCleanOut, "Explorer", "<nil>")
		for h := range a.comboCtrls {
			setWindowTheme(h, "<nil>", "<nil>")
		}
		for h := range a.checkCtrls {
			setWindowTheme(h, "<nil>", "<nil>")
		}
	}
}

func (a *App) populatePresets() {
	a.suppressEvt = true
	defer func() { a.suppressEvt = false }()

	comboReset(a.cmbPreset)
	selIdx := 0
	for i, p := range a.profiles {
		comboAdd(a.cmbPreset, p.Name)
		if p.Name == a.profile.Name {
			selIdx = i
		}
	}
	if len(a.profiles) == 0 {
		name := a.profile.Name
		if name == "" {
			name = "通用直连"
		}
		comboAdd(a.cmbPreset, name)
	}
	comboSetSel(a.cmbPreset, selIdx)
}

func (a *App) renderRemotes(selected string) {
	a.suppressEvt = true
	defer func() { a.suppressEvt = false }()

	for _, cmb := range []uintptr{a.cmbRemote, a.cmbRsRemote} {
		comboReset(cmb)
		if len(a.remotes) == 0 {
			if selected != "" {
				comboAdd(cmb, selected+"（未在 rclone.conf 找到）")
			} else {
				comboAdd(cmb, "未发现远端（请在「配置网关」指定 rclone.conf）")
			}
			comboSetSel(cmb, 0)
			continue
		}
		selIdx := 0
		matched := false
		for i, rm := range a.remotes {
			label := fmt.Sprintf("%s  (%s)", rm.Name, rm.Type)
			if len(rm.Chain) > 1 {
				label = fmt.Sprintf("%s  [%s]", rm.Name, strings.Join(rm.Chain, " -> "))
			}
			comboAdd(cmb, label)
			if rm.Name == selected {
				selIdx = i
				matched = true
			}
		}
		if !matched && selected != "" {
			comboAdd(cmb, selected+"（自定义）")
			selIdx = len(a.remotes)
		}
		comboSetSel(cmb, selIdx)
	}
}

func (a *App) selectedRemoteName(cmb uintptr) string {
	idx := comboGetSel(cmb)
	if idx >= 0 && idx < len(a.remotes) {
		return a.remotes[idx].Name
	}
	txt := strings.TrimSpace(comboGetText(cmb))
	if txt == "" || strings.HasPrefix(txt, "未发现远端") {
		return ""
	}
	for _, sep := range []string{" ", "（", "[", "("} {
		if i := strings.Index(txt, sep); i > 0 {
			return strings.TrimSpace(txt[:i])
		}
	}
	return txt
}

func (a *App) applyProfileToUI(p config.Profile) {
	a.suppressEvt = true
	a.profile = p
	a.renderRemotes(p.Rclone.Remote)
	setWindowText(a.editRemotePath, p.Rclone.RemotePath)
	setWindowText(a.editRsPath, p.Rclone.RemotePath)

	mode := p.Transfer.SliceMode
	if mode == "" {
		mode = "auto"
	}
	checkSet(a.radAuto, mode == "auto")
	checkSet(a.radAlways, mode == "always")
	checkSet(a.radNever, mode == "never")

	thNum, thUnit := splitSizeExpr(p.Transfer.SliceThreshold, "8", "G")
	setWindowText(a.editThresh, thNum)
	if thUnit == "M" {
		comboSetSel(a.cmbThresh, 1)
	} else {
		comboSetSel(a.cmbThresh, 0)
	}

	slNum, slUnit := splitSizeExpr(p.Transfer.SliceSize, "7", "G")
	setWindowText(a.editSlice, slNum)
	if slUnit == "M" {
		comboSetSel(a.cmbSlice, 1)
	} else {
		comboSetSel(a.cmbSlice, 0)
	}

	bwNum, bwUnit := splitSizeExpr(p.Transfer.BandwidthLimit, "0", "M")
	setWindowText(a.editBw, bwNum)
	if bwUnit == "K" {
		comboSetSel(a.cmbBw, 1)
	} else {
		comboSetSel(a.cmbBw, 0)
	}

	transfers := p.Transfer.Transfers
	if transfers <= 0 {
		transfers = 3
	}
	setWindowText(a.editTransfers, strconv.Itoa(transfers))
	setWindowText(a.editParity, strconv.Itoa(maxInt(0, p.Transfer.ParityShards)))

	switch p.Transfer.VerifyMode {
	case "sample":
		comboSetSel(a.cmbVerify, 1)
	case "quick":
		comboSetSel(a.cmbVerify, 2)
	case "none":
		comboSetSel(a.cmbVerify, 3)
	default:
		comboSetSel(a.cmbVerify, 0)
	}

	checkSet(a.chkResume, p.Transfer.Resume)
	checkSet(a.chkDeleteLocal, p.Transfer.DeleteLocal)

	// Settings tab
	setWindowText(a.editCfgConf, p.Rclone.ConfigPath)
	hm := p.Transfer.HardMaxSlice
	if hm == "" {
		hm = "0"
	}
	setWindowText(a.editCfgHardMax, hm)
	setWindowText(a.editCfgChunkCheck, p.Rclone.ChunkCheckRemote)
	setWindowText(a.editCfgRetries, strconv.Itoa(p.Transfer.Retries))
	setWindowText(a.editCfgLowRetries, strconv.Itoa(p.Transfer.LowLevelRetries))
	setWindowText(a.editCfgTimeout, strconv.Itoa(maxInt(30, p.Transfer.TimeoutSec)))
	setWindowText(a.editCfgConTimeout, strconv.Itoa(maxInt(5, p.Transfer.ContimeoutSec)))
	setWindowText(a.editCfgStall, strconv.Itoa(maxInt(5, p.Transfer.StallSeconds)))

	switch strings.ToLower(strings.TrimSpace(p.Gateway.Type)) {
	case "openlist":
		comboSetSel(a.cmbGwType, 1)
	case "http":
		comboSetSel(a.cmbGwType, 2)
	default:
		comboSetSel(a.cmbGwType, 0)
	}
	host := p.Gateway.Host
	if host == "" {
		host = "127.0.0.1"
	}
	setWindowText(a.editGwHost, host)
	port := p.Gateway.Port
	if port <= 0 {
		port = 5244
	}
	setWindowText(a.editGwPort, strconv.Itoa(port))
	hp := p.Gateway.HealthPath
	if hp == "" {
		hp = "/ping"
	}
	setWindowText(a.editGwHealth, hp)
	setWindowText(a.editGwStartCmd, p.Gateway.StartCommand)
	setWindowText(a.editGwWorkDir, p.Gateway.WorkDir)

	a.suppressEvt = false
	a.syncSliceInputs()
	a.syncGatewayInputs()
	a.updatePlanPreview()
}

func (a *App) collectProfileFromUI() config.Profile {
	p := a.profile
	p.Rclone.BinaryPath = ""
	p.Rclone.ConfigPath = strings.TrimSpace(getWindowText(a.editCfgConf))
	p.Rclone.Remote = a.selectedRemoteName(a.cmbRemote)
	p.Rclone.RemotePath = strings.TrimSpace(getWindowText(a.editRemotePath))
	p.Rclone.ChunkCheckRemote = strings.TrimSpace(getWindowText(a.editCfgChunkCheck))

	mode := "auto"
	if checkGet(a.radAlways) {
		mode = "always"
	} else if checkGet(a.radNever) {
		mode = "never"
	}
	thUnit := "G"
	if comboGetSel(a.cmbThresh) == 1 {
		thUnit = "M"
	}
	slUnit := "G"
	if comboGetSel(a.cmbSlice) == 1 {
		slUnit = "M"
	}
	bwUnit := "M"
	if comboGetSel(a.cmbBw) == 1 {
		bwUnit = "K"
	}
	verify := "full"
	switch comboGetSel(a.cmbVerify) {
	case 1:
		verify = "sample"
	case 2:
		verify = "quick"
	case 3:
		verify = "none"
	}

	p.Transfer.SliceMode = mode
	p.Transfer.SliceThreshold = joinSizeExpr(getWindowText(a.editThresh), thUnit)
	p.Transfer.SliceSize = joinSizeExpr(getWindowText(a.editSlice), slUnit)
	p.Transfer.BandwidthLimit = joinSizeExpr(getWindowText(a.editBw), bwUnit)
	p.Transfer.HardMaxSlice = strings.TrimSpace(getWindowText(a.editCfgHardMax))
	if p.Transfer.HardMaxSlice == "" {
		p.Transfer.HardMaxSlice = "0"
	}
	p.Transfer.VerifyMode = verify
	p.Transfer.ParityShards = parseIntRaw(getWindowText(a.editParity), 0)
	p.Transfer.Resume = checkGet(a.chkResume)
	p.Transfer.DeleteLocal = checkGet(a.chkDeleteLocal)
	p.Transfer.Transfers = parseIntRaw(getWindowText(a.editTransfers), 3)
	p.Transfer.Retries = parseIntOr(getWindowText(a.editCfgRetries), 10, 0, 100)
	p.Transfer.LowLevelRetries = parseIntOr(getWindowText(a.editCfgLowRetries), 20, 0, 200)
	p.Transfer.TimeoutSec = parseIntOr(getWindowText(a.editCfgTimeout), 600, 30, 86400)
	p.Transfer.ContimeoutSec = parseIntOr(getWindowText(a.editCfgConTimeout), 60, 5, 600)
	p.Transfer.StallSeconds = parseIntOr(getWindowText(a.editCfgStall), 20, 5, 600)

	gwType := "none"
	gwName := ""
	switch comboGetSel(a.cmbGwType) {
	case 1:
		gwType = "openlist"
		gwName = "OpenList"
	case 2:
		gwType = "http"
		gwName = "HTTP 网关"
	}
	p.Gateway.Type = gwType
	p.Gateway.Name = gwName
	p.Gateway.Host = strings.TrimSpace(getWindowText(a.editGwHost))
	p.Gateway.Port = parseIntOr(getWindowText(a.editGwPort), 5244, 0, 65535)
	p.Gateway.HealthPath = strings.TrimSpace(getWindowText(a.editGwHealth))
	p.Gateway.StartCommand = strings.TrimSpace(getWindowText(a.editGwStartCmd))
	p.Gateway.WorkDir = strings.TrimSpace(getWindowText(a.editGwWorkDir))
	return p
}

func (a *App) syncSliceInputs() {
	a.taskMu.Lock()
	active := a.taskActive
	a.taskMu.Unlock()

	isAuto := checkGet(a.radAuto)
	isNever := checkGet(a.radNever)
	enableWin(a.editThresh, !active && isAuto)
	enableWin(a.cmbThresh, !active && isAuto)
	enableWin(a.editSlice, !active && !isNever)
	enableWin(a.cmbSlice, !active && !isNever)
	enableWin(a.editParity, !active && !isNever)
	enableWin(a.btnStartUpload, !active)
	enableWin(a.btnStartRestore, !active)
	enableWin(a.btnCancelUpload, active)
	enableWin(a.btnCancelRestore, active)
}

func (a *App) syncGatewayInputs() {
	enabled := comboGetSel(a.cmbGwType) != 0
	for _, h := range []uintptr{a.editGwHost, a.editGwPort, a.editGwHealth, a.editGwStartCmd, a.editGwWorkDir} {
		enableWin(h, enabled)
	}
}

func (a *App) updatePlanPreview() {
	src := strings.TrimSpace(getWindowText(a.editSrc))
	if src == "" {
		delete(a.accentLbls, a.lblPlanPreview)
		setWindowText(a.lblPlanPreview, "未选择文件。选定文件、拖拽文件或调整分片数字后，这里会实时显示分片计划。")
		return
	}
	fi, err := os.Stat(src)
	if err != nil {
		a.accentLbls[a.lblPlanPreview] = a.res.pal.Warning
		setWindowText(a.lblPlanPreview, "文件不存在或无法读取，请检查路径。")
		return
	}
	if fi.IsDir() {
		a.accentLbls[a.lblPlanPreview] = a.res.pal.Warning
		setWindowText(a.lblPlanPreview, "当前仅支持单个文件（如大体积归档包或镜像文件）。")
		return
	}
	p := a.collectProfileFromUI()
	if err := a.validateNumericInputs(); err != nil {
		a.accentLbls[a.lblPlanPreview] = a.res.pal.Danger
		setWindowText(a.lblPlanPreview, "参数有误: "+err.Error())
		_, _, _ = procInvalidateRect.Call(a.lblPlanPreview, 0, 1)
		return
	}
	pl, err := engine.BuildSlicePlan(src, fi.Size(), p.Transfer)
	if err != nil {
		a.accentLbls[a.lblPlanPreview] = a.res.pal.Danger
		setWindowText(a.lblPlanPreview, "参数有误: "+err.Error())
		return
	}
	if pl.UseSlice {
		a.accentLbls[a.lblPlanPreview] = a.res.pal.Accent
		summary := fmt.Sprintf("共 %d 片", pl.PartCount)
		if pl.ParityShards > 0 {
			summary = fmt.Sprintf("共 %d 数据片 + %d RS 校验片", pl.PartCount, pl.ParityShards)
		}
		setWindowText(a.lblPlanPreview, fmt.Sprintf("文件大小 %s  ｜  %s（%s）", config.FormatBytes(pl.TotalBytes), pl.Reason, summary))
	} else {
		a.accentLbls[a.lblPlanPreview] = a.res.pal.Success
		setWindowText(a.lblPlanPreview, fmt.Sprintf("文件大小 %s  ｜  %s", config.FormatBytes(pl.TotalBytes), pl.Reason))
	}
	_, _, _ = procInvalidateRect.Call(a.lblPlanPreview, 0, 1)
}
