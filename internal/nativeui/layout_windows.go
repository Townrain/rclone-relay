//go:build windows

package nativeui

import "unsafe"

// placeLabelWithHelp positions a label cleanly sized to its measured text width,
// placing a crisp circular (?) help button directly to its right with zero overlap.
func (a *App) placeLabelWithHelp(lbl, hlp uintptr, x, y, maxW, h int32) {
	s := a.res.s
	if hlp == 0 {
		moveWin(lbl, x, y, maxW, h)
		return
	}
	helpSz := s(17)
	gap := s(4)
	tw := measureTextWidth(a.hwnd, a.res.fontUI, getWindowText(lbl)) + s(4)
	limit := maxW - helpSz - gap
	if limit < s(32) {
		limit = s(32)
	}
	if tw > limit {
		tw = limit
	}
	moveWin(lbl, x, y, tw, h)
	hy := y + (h-helpSz)/2
	moveWin(hlp, x+tw+gap, hy, helpSz, helpSz)
}

// placeCheckWithHelp positions a native checkbox tightly to its text width + box glyph,
// placing a crisp circular (?) help button directly after the checkbox label.
func (a *App) placeCheckWithHelp(chk, hlp uintptr, x, y, maxW, h int32) {
	s := a.res.s
	if hlp == 0 {
		moveWin(chk, x, y, maxW, h)
		return
	}
	helpSz := s(17)
	gap := s(4)
	tw := measureTextWidth(a.hwnd, a.res.fontUI, getWindowText(chk)) + s(24)
	limit := maxW - helpSz - gap
	if limit < s(48) {
		limit = s(48)
	}
	if tw > limit {
		tw = limit
	}
	moveWin(chk, x, y, tw, h)
	hy := y + (h-helpSz)/2
	moveWin(hlp, x+tw+gap, hy, helpSz, helpSz)
}

// relayout positions every control cleanly based on current client dimensions and DPI.
func (a *App) relayout() {
	if a.hwnd == 0 {
		return
	}
	var cr rect
	_, _, _ = procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&cr)))
	w := cr.Right - cr.Left
	h := cr.Bottom - cr.Top
	if w < 200 || h < 200 {
		return
	}

	s := a.res.s
	margin := s(14)
	headerH := s(50)
	teleH := s(156)

	// Major structural regions
	a.rcHeader = rect{Left: 0, Top: 0, Right: w, Bottom: headerH}
	a.rcTeleCard = rect{Left: margin, Top: h - margin - teleH, Right: w - margin, Bottom: h - margin}
	a.rcMainCard = rect{Left: margin, Top: headerH + s(10), Right: w - margin, Bottom: a.rcTeleCard.Top - s(10)}

	// 1. Header controls
	tabW := s(82)
	tabH := s(30)
	tabY := (headerH - tabH) / 2
	tabX := s(172)
	for i := 0; i < 4; i++ {
		moveWin(a.tabButtons[i], tabX+int32(i)*(tabW+s(6)), tabY, tabW, tabH)
	}

	themeW := s(54)
	themeH := s(26)
	themeX := w - margin - themeW
	themeY := (headerH - themeH) / 2
	moveWin(a.btnTheme, themeX, themeY, themeW, themeH)

	startGwW := s(72)
	startGwX := themeX - s(8) - startGwW
	moveWin(a.btnStartGw, startGwX, themeY, startGwW, themeH)

	gwStatusLeft := tabX + 4*(tabW+s(6)) + s(14)
	gwStatusRight := startGwX - s(8)
	if gwStatusRight < gwStatusLeft+s(80) {
		gwStatusRight = gwStatusLeft + s(80)
	}
	a.rcGwStatus = rect{Left: gwStatusLeft, Top: themeY, Right: gwStatusRight, Bottom: themeY + themeH}

	// Shared card inner geometry
	inX := a.rcMainCard.Left + s(16)
	inW := (a.rcMainCard.Right - a.rcMainCard.Left) - s(32)
	inY := a.rcMainCard.Top + s(12)
	inBottom := a.rcMainCard.Bottom - s(12)
	gap := s(12)
	lblH := s(20)
	ctrlH := s(26)
	cmbDrop := s(200)
	helpSz := s(17)

	// ===== TAB 0: 上传 =====
	{
		y := inY
		// Row 1: Source file label (?) + Preset selector (?) (right-aligned)
		presetCmbW := s(250)
		presetLblAreaW := s(84)
		a.placeLabelWithHelp(a.lblSrc, a.hlpSrc, inX, y, inW-presetLblAreaW-presetCmbW-s(16), lblH)
		presetLblX := inX + inW - presetCmbW - presetLblAreaW - s(4)
		a.placeLabelWithHelp(a.lblPreset, a.hlpPreset, presetLblX, y, presetLblAreaW, lblH)
		moveWin(a.cmbPreset, inX+inW-presetCmbW, y-s(2), presetCmbW, cmbDrop)
		y += lblH + s(6)

		// Row 2: Source path edit + Browse button
		btnW := s(94)
		moveWin(a.editSrc, inX, y, inW-btnW-s(8), ctrlH)
		moveWin(a.btnBrowseSrc, inX+inW-btnW, y, btnW, ctrlH)
		y += ctrlH + s(6)

		// Row 3: Live plan preview strip
		moveWin(a.lblPlanPreview, inX, y, inW, s(20))
		y += s(25)

		// Row 4: Remote (?) + Remote path (?) (2 columns)
		col2W := (inW - gap) / 2
		a.placeLabelWithHelp(a.lblRemote, a.hlpRemote, inX, y, col2W, lblH)
		a.placeLabelWithHelp(a.lblRemotePath, a.hlpRemotePath, inX+col2W+gap, y, col2W, lblH)
		y += lblH + s(3)
		moveWin(a.cmbRemote, inX, y, col2W, cmbDrop)
		moveWin(a.editRemotePath, inX+col2W+gap, y, col2W, ctrlH)
		y += ctrlH + s(10)

		// Row 5: Slice mode (?) + radio row
		a.placeLabelWithHelp(a.lblSliceMode, a.hlpSliceMode, inX, y+s(1), s(88), lblH)
		rx := inX + s(96)
		moveWin(a.radAuto, rx, y, s(134), s(22))
		moveWin(a.radAlways, rx+s(142), y, s(94), s(22))
		moveWin(a.radNever, rx+s(244), y, s(156), s(22))
		y += s(28)

		// Row 6: Threshold (?) + Slice size (?) + Bandwidth (?) (3 columns)
		col3W := (inW - 2*gap) / 3
		unitW := s(64)
		a.placeLabelWithHelp(a.lblThresh, a.hlpThresh, inX, y, col3W, lblH)
		a.placeLabelWithHelp(a.lblSliceSz, a.hlpSliceSz, inX+col3W+gap, y, col3W, lblH)
		a.placeLabelWithHelp(a.lblBw, a.hlpBw, inX+2*(col3W+gap), y, col3W, lblH)
		y += lblH + s(3)

		moveWin(a.editThresh, inX, y, col3W-unitW-s(6), ctrlH)
		moveWin(a.cmbThresh, inX+col3W-unitW, y, unitW, cmbDrop)

		x2 := inX + col3W + gap
		moveWin(a.editSlice, x2, y, col3W-unitW-s(6), ctrlH)
		moveWin(a.cmbSlice, x2+col3W-unitW, y, unitW, cmbDrop)

		x3 := inX + 2*(col3W+gap)
		moveWin(a.editBw, x3, y, col3W-unitW-s(6), ctrlH)
		moveWin(a.cmbBw, x3+col3W-unitW, y, unitW, cmbDrop)
		y += ctrlH + s(10)

		// Row 7: Transfers (?) + RS Parity (?) + Verify mode (?)
		trW := s(112)
		parW := s(116)
		a.placeLabelWithHelp(a.lblTransfers, a.hlpTransfers, inX, y, trW, lblH)
		a.placeLabelWithHelp(a.lblParity, a.hlpParity, inX+trW+gap, y, parW, lblH)
		vX := inX + trW + parW + 2*gap
		vW := inW - trW - parW - 2*gap
		a.placeLabelWithHelp(a.lblVerify, a.hlpVerify, vX, y, vW, lblH)
		y += lblH + s(3)
		moveWin(a.editTransfers, inX, y, trW, ctrlH)
		moveWin(a.editParity, inX+trW+gap, y, parW, ctrlH)
		moveWin(a.cmbVerify, vX, y, vW, cmbDrop)
		y += ctrlH + s(10)

		// Row 8: Checkboxes with (?) badges (2 columns)
		a.placeCheckWithHelp(a.chkResume, a.hlpResume, inX, y, col2W, s(22))
		a.placeCheckWithHelp(a.chkDeleteLocal, a.hlpDeleteLocal, inX+col2W+gap, y, col2W, s(22))
		y += s(30)

		// Row 9: Action buttons anchored cleanly at bottom of card
		actY := y
		if actY < inBottom-s(34) {
			actY = inBottom - s(34)
		}
		moveWin(a.btnStartUpload, inX, actY, s(152), s(32))
		moveWin(a.btnCancelUpload, inX+s(164), actY, s(104), s(32))
	}

	// ===== TAB 1: 分卷还原 =====
	{
		y := inY
		btnScanW := s(94)
		remW := (inW - btnScanW - 2*gap) * 48 / 100
		pathW := inW - btnScanW - 2*gap - remW
		moveWin(a.lblRsRemote, inX, y, remW, lblH)
		a.placeLabelWithHelp(a.lblRsPath, a.hlpRsScan, inX+remW+gap, y, pathW, lblH)
		y += lblH + s(3)
		moveWin(a.cmbRsRemote, inX, y, remW, cmbDrop)
		moveWin(a.editRsPath, inX+remW+gap, y, pathW, ctrlH)
		moveWin(a.btnScanRestore, inX+inW-btnScanW, y, btnScanW, ctrlH)
		y += ctrlH + s(8)

		bottomFieldsH := lblH + s(3) + ctrlH + s(8) + lblH + s(3) + ctrlH + s(10) + s(32)
		lvH := inBottom - y - bottomFieldsH - s(8)
		if lvH < s(84) {
			lvH = s(84)
		}
		moveWin(a.lvRestore, inX, y, inW, lvH)
		c0, c1, c2 := s(280), s(70), s(120)
		c3 := inW - c0 - c1 - c2 - s(24)
		if c3 < s(180) {
			c3 = s(180)
		}
		lvSetColumnWidth(a.lvRestore, 0, c0)
		lvSetColumnWidth(a.lvRestore, 1, c1)
		lvSetColumnWidth(a.lvRestore, 2, c2)
		lvSetColumnWidth(a.lvRestore, 3, c3)
		y += lvH + s(8)

		col2W := (inW - gap) / 2
		a.placeLabelWithHelp(a.lblRsBase, a.hlpRsBase, inX, y, col2W, lblH)
		a.placeLabelWithHelp(a.lblRsMD5, a.hlpRsMD5, inX+col2W+gap, y, col2W, lblH)
		y += lblH + s(3)
		moveWin(a.editRsBase, inX, y, col2W, ctrlH)
		moveWin(a.editRsMD5, inX+col2W+gap, y, col2W, ctrlH)
		y += ctrlH + s(8)

		a.placeLabelWithHelp(a.lblRsOut, a.hlpRsOut, inX, y, inW, lblH)
		y += lblH + s(3)
		btnOutW := s(94)
		moveWin(a.editRsOut, inX, y, inW-btnOutW-s(8), ctrlH)
		moveWin(a.btnBrowseOut, inX+inW-btnOutW, y, btnOutW, ctrlH)
		y += ctrlH + s(10)

		moveWin(a.btnStartRestore, inX, y, s(152), s(32))
		moveWin(a.btnCancelRestore, inX+s(164), y, s(104), s(32))
	}

	// ===== TAB 2: 自检清理 =====
	{
		y := inY
		docBtnW := s(176)
		moveWin(a.btnRunDoctor, inX, y, docBtnW, s(30))
		moveWin(a.hlpDoctor, inX+docBtnW+s(8), y+(s(30)-helpSz)/2, helpSz, helpSz)
		y += s(38)

		cleanAreaH := s(142)
		lvH := inBottom - y - cleanAreaH - s(10)
		if lvH < s(100) {
			lvH = s(100)
		}
		moveWin(a.lvDoctor, inX, y, inW, lvH)
		d0, d1 := s(175), s(72)
		d2 := inW - d0 - d1 - s(24)
		if d2 < s(260) {
			d2 = s(260)
		}
		lvSetColumnWidth(a.lvDoctor, 0, d0)
		lvSetColumnWidth(a.lvDoctor, 1, d1)
		lvSetColumnWidth(a.lvDoctor, 2, d2)
		y += lvH + s(10)

		a.placeLabelWithHelp(a.lblCleanTitle, a.hlpCleanup, inX, y, inW, lblH)
		y += lblH + s(5)
		moveWin(a.btnCleanPreview, inX, y, s(130), s(28))
		moveWin(a.btnCleanExec, inX+s(142), y, s(156), s(28))
		y += s(34)
		outH := inBottom - y
		if outH < s(56) {
			outH = s(56)
		}
		moveWin(a.editCleanOut, inX, y, inW, outH)
	}

	// ===== TAB 3: 配置网关 =====
	{
		y := inY
		btnSmallW := s(72)
		btnScanW := s(84)

		// Row 1: Embedded engine info + Export encrypted rclone.conf button
		expBtnW := s(162)
		moveWin(a.lblEngineInfo, inX, y+s(4), inW-expBtnW-s(10), ctrlH)
		moveWin(a.btnExportEncConf, inX+inW-expBtnW, y+s(2), expBtnW, ctrlH)
		y += ctrlH + s(12)

		// Row 2: rclone.conf (?)
		a.placeLabelWithHelp(a.lblCfgConf, a.hlpCfgConf, inX, y, inW, lblH)
		y += lblH + s(2)
		confEditW := inW - btnSmallW - btnScanW - s(16)
		moveWin(a.editCfgConf, inX, y, confEditW, ctrlH)
		moveWin(a.btnBrowseConf, inX+confEditW+s(8), y, btnSmallW, ctrlH)
		moveWin(a.btnRescanRemotes, inX+confEditW+btnSmallW+s(16), y, btnScanW, ctrlH)
		y += ctrlH + s(6)

		// Row 3: Hard max (?) + Chunk check remote (?) (2 columns)
		col2W := (inW - gap) / 2
		a.placeLabelWithHelp(a.lblCfgHardMax, a.hlpCfgHardMax, inX, y, col2W, lblH)
		a.placeLabelWithHelp(a.lblCfgChunkCheck, a.hlpCfgChunk, inX+col2W+gap, y, col2W, lblH)
		y += lblH + s(2)
		moveWin(a.editCfgHardMax, inX, y, col2W, ctrlH)
		moveWin(a.editCfgChunkCheck, inX+col2W+gap, y, col2W, ctrlH)
		y += ctrlH + s(6)

		// Row 4: 5 numeric advanced fields (with (?) on first label)
		col5W := (inW - 4*s(8)) / 5
		advLbls := []uintptr{a.lblCfgRetries, a.lblCfgLowRetries, a.lblCfgTimeout, a.lblCfgConTimeout, a.lblCfgStall}
		advEdits := []uintptr{a.editCfgRetries, a.editCfgLowRetries, a.editCfgTimeout, a.editCfgConTimeout, a.editCfgStall}
		for i := 0; i < 5; i++ {
			x := inX + int32(i)*(col5W+s(8))
			if i == 0 {
				a.placeLabelWithHelp(advLbls[i], a.hlpCfgRetry, x, y, col5W, lblH)
			} else {
				moveWin(advLbls[i], x, y, col5W, lblH)
			}
			moveWin(advEdits[i], x, y+lblH+s(2), col5W, ctrlH)
		}
		y += lblH + s(2) + ctrlH + s(8)

		// Row 5: Gateway type (?) + Host + Port + HealthPath
		gwTypeW := s(212)
		gwPortW := s(72)
		gwHealthW := s(96)
		gwHostW := inW - gwTypeW - gwPortW - gwHealthW - 3*s(8)
		if gwHostW < s(100) {
			gwHostW = s(100)
		}
		gx := inX
		a.placeLabelWithHelp(a.lblGwType, a.hlpGwType, gx, y, gwTypeW, lblH)
		moveWin(a.cmbGwType, gx, y+lblH+s(2), gwTypeW, cmbDrop)
		gx += gwTypeW + s(8)

		moveWin(a.lblGwHost, gx, y, gwHostW, lblH)
		moveWin(a.editGwHost, gx, y+lblH+s(2), gwHostW, ctrlH)
		gx += gwHostW + s(8)

		moveWin(a.lblGwPort, gx, y, gwPortW, lblH)
		moveWin(a.editGwPort, gx, y+lblH+s(2), gwPortW, ctrlH)
		gx += gwPortW + s(8)

		moveWin(a.lblGwHealth, gx, y, gwHealthW, lblH)
		moveWin(a.editGwHealth, gx, y+lblH+s(2), gwHealthW, ctrlH)
		y += lblH + s(2) + ctrlH + s(6)

		// Row 6: Gateway start cmd + work dir (2 columns)
		moveWin(a.lblGwStartCmd, inX, y, col2W, lblH)
		moveWin(a.lblGwWorkDir, inX+col2W+gap, y, col2W, lblH)
		y += lblH + s(2)
		moveWin(a.editGwStartCmd, inX, y, col2W, ctrlH)
		moveWin(a.editGwWorkDir, inX+col2W+gap, y, col2W, ctrlH)
		y += ctrlH + s(10)

		actY := y
		if actY < inBottom-s(32) {
			actY = inBottom - s(32)
		}
		moveWin(a.btnApplySettings, inX, actY, s(144), s(30))
		moveWin(a.btnSaveProfile, inX+s(156), actY, s(232), s(30))
	}

	// ===== Docked Telemetry Card internals =====
	telePadX := s(16)
	a.rcProgTrack = rect{
		Left:   a.rcTeleCard.Left + telePadX,
		Top:    a.rcTeleCard.Top + s(36),
		Right:  a.rcTeleCard.Right - telePadX,
		Bottom: a.rcTeleCard.Top + s(44),
	}
	logTop := a.rcProgTrack.Bottom + s(24)
	logH := a.rcTeleCard.Bottom - s(10) - logTop
	if logH < s(48) {
		logH = s(48)
	}
	moveWin(a.editLogs, a.rcTeleCard.Left+telePadX, logTop, (a.rcTeleCard.Right-a.rcTeleCard.Left)-2*telePadX, logH)
}
