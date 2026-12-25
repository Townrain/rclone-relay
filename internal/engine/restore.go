package engine

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"rclone-relay/internal/config"
	"rclone-relay/internal/rclone"
)

// Supports both current self-describing format (<base>.part001of015<ext>)
// and legacy format (<base>.part001<ext>) for backward compatibility.
var partFileRe = regexp.MustCompile(`^(.+?)\.part(\d+)(?:of(\d+))?(\.[^.]+)?$`)

type RemoteSlice struct {
	Name          string `json:"name"`
	Number        int    `json:"number"`
	DeclaredTotal int    `json:"declared_total,omitempty"`
	Bytes         int64  `json:"bytes"`
}

type SliceGroup struct {
	BaseName          string        `json:"base_name"`
	Ext               string        `json:"ext"`
	SuggestedName     string        `json:"suggested_name"`
	Count             int           `json:"count"`
	ExpectedCount     int           `json:"expected_count,omitempty"`
	MaxNumber         int           `json:"max_number"`
	TotalBytes        int64         `json:"total_bytes"`
	Complete          bool          `json:"complete"`
	LegacyFormat      bool          `json:"legacy_format,omitempty"`
	HasManifest       bool          `json:"has_manifest,omitempty"`
	ParityCount       int           `json:"parity_count,omitempty"`
	ExpectedParity    int           `json:"expected_parity,omitempty"`
	HealPossible      bool          `json:"heal_possible,omitempty"`
	MissingParts      []int         `json:"missing_parts"`
	DupParts          []int         `json:"dup_parts"`
	MixedTotals       []int         `json:"mixed_totals,omitempty"`
	ParityMixedTotals []int         `json:"parity_mixed_totals,omitempty"`
	ParityDupParts    []int         `json:"parity_dup_parts,omitempty"`
	Parts             []RemoteSlice `json:"parts"`
	ParityParts       []RemoteSlice `json:"parity_parts,omitempty"`
}

type RestoreRequest struct {
	TaskID      string
	RemoteDir   string
	BaseName    string
	OutputPath  string
	ExpectedMD5 string // Accepts either 32-hex MD5 or 64-hex SHA-256 (auto-detected)
	StallSec    int
}

type RestoreResult struct {
	BaseName    string
	OutputPath  string
	PartCount   int
	TotalBytes  int64
	MD5         string
	SHA256      string
	Healed      bool
	HealedParts []int
	Elapsed     time.Duration
}

// ListSliceGroups inspects remoteDir and groups *.partNNNofMMM* / *.partNNN* files
// by (BaseName + Ext), associating any RS parity shards (*.parityNNNofPPP.rs) and
// remote manifests (*.relay.json) with strict continuity, tail-truncation, and self-heal checks.
func ListSliceGroups(ctx context.Context, client *rclone.Client, remoteDir string) ([]SliceGroup, error) {
	entries, err := client.LsfFiles(ctx, remoteDir)
	if err != nil {
		return nil, err
	}

	type acc struct {
		base           string
		ext            string
		parts          []RemoteSlice
		parityParts    []RemoteSlice
		expectedParity int
		hasManifest    bool
	}
	byName := map[string]*acc{}
	getAcc := func(suggested, base, ext string) *acc {
		a, ok := byName[suggested]
		if !ok {
			a = &acc{base: base, ext: ext}
			byName[suggested] = a
		}
		return a
	}

	manifestFiles := map[string]bool{}
	for _, e := range entries {
		if strings.HasSuffix(e.Path, ".relay.json") {
			orig := strings.TrimSuffix(e.Path, ".relay.json")
			if orig != "" {
				manifestFiles[orig] = true
			}
			continue
		}
		if pm := parityFileRe.FindStringSubmatch(e.Path); pm != nil {
			num, e1 := strconv.Atoi(pm[2])
			tot, e2 := strconv.Atoi(pm[3])
			if e1 != nil || e2 != nil || num <= 0 || tot <= 0 {
				continue
			}
			suggested := pm[1]
			ext := filepath.Ext(suggested)
			base := strings.TrimSuffix(suggested, ext)
			a := getAcc(suggested, base, ext)
			a.parityParts = append(a.parityParts, RemoteSlice{
				Name:          e.Path,
				Number:        num,
				DeclaredTotal: tot,
				Bytes:         e.Size,
			})
			if tot > a.expectedParity {
				a.expectedParity = tot
			}
			continue
		}
		if m := partFileRe.FindStringSubmatch(e.Path); m != nil {
			num, err := strconv.Atoi(m[2])
			if err != nil || num <= 0 {
				continue
			}
			var declTotal int
			if m[3] != "" {
				dt, dtErr := strconv.Atoi(m[3])
				if dtErr != nil || dt <= 0 {
					continue
				}
				declTotal = dt
			}
			base := m[1]
			ext := m[4]
			suggested := base + ext
			a := getAcc(suggested, base, ext)
			a.parts = append(a.parts, RemoteSlice{
				Name:          e.Path,
				Number:        num,
				DeclaredTotal: declTotal,
				Bytes:         e.Size,
			})
		}
	}

	for name, a := range byName {
		if manifestFiles[name] {
			a.hasManifest = true
		}
	}

	names := make([]string, 0, len(byName))
	for k, a := range byName {
		if len(a.parts) > 0 || len(a.parityParts) > 0 {
			names = append(names, k)
		}
	}
	sort.Strings(names)

	groups := make([]SliceGroup, 0, len(names))
	for _, suggested := range names {
		a := byName[suggested]
		sort.Slice(a.parts, func(i, j int) bool {
			if a.parts[i].Number != a.parts[j].Number {
				return a.parts[i].Number < a.parts[j].Number
			}
			return a.parts[i].Name < a.parts[j].Name
		})
		sort.Slice(a.parityParts, func(i, j int) bool {
			if a.parityParts[i].Number != a.parityParts[j].Number {
				return a.parityParts[i].Number < a.parityParts[j].Number
			}
			return a.parityParts[i].Name < a.parityParts[j].Name
		})

		seen := map[int]int{}
		totalsSet := map[int]bool{}
		var maxNum int
		var totalBytes int64
		for _, p := range a.parts {
			seen[p.Number]++
			totalsSet[p.DeclaredTotal] = true
			if p.Number > maxNum {
				maxNum = p.Number
			}
			totalBytes += p.Bytes
		}

		// Deduplicate and check consistency of RS parity shards
		paritySeen := map[int]int{}
		parityTotalsSet := map[int]bool{}
		for _, p := range a.parityParts {
			paritySeen[p.Number]++
			if p.DeclaredTotal > 0 {
				parityTotalsSet[p.DeclaredTotal] = true
			}
		}
		var parityMixedTotals []int
		if len(parityTotalsSet) > 1 {
			for t := range parityTotalsSet {
				parityMixedTotals = append(parityMixedTotals, t)
			}
			sort.Ints(parityMixedTotals)
		}
		var parityDups []int
		for num, cnt := range paritySeen {
			if cnt > 1 {
				parityDups = append(parityDups, num)
			}
		}
		sort.Ints(parityDups)

		var declaredTotal int
		var mixedTotals []int
		legacyFormat := false
		if len(totalsSet) == 1 {
			for t := range totalsSet {
				declaredTotal = t
			}
			legacyFormat = declaredTotal == 0
		} else if len(totalsSet) > 1 {
			for t := range totalsSet {
				mixedTotals = append(mixedTotals, t)
			}
			sort.Ints(mixedTotals)
			for _, t := range mixedTotals {
				if t > declaredTotal {
					declaredTotal = t
				}
			}
		}

		// Edge case: all K data slices were lost, leaving only parity shards + .relay.json manifest.
		// Peek the tiny ~2 KB manifest so ListSliceGroups reports accurate ExpectedCount & HealPossible!
		if len(a.parts) == 0 && len(a.parityParts) > 0 && a.hasManifest {
			if m, mErr := loadRemoteManifest(ctx, client, remoteDir, suggested); mErr == nil {
				declaredTotal = m.DataShards
				totalBytes = m.TotalBytes
				if m.ParityShards > 0 {
					a.expectedParity = m.ParityShards
				}
			}
		}

		targetTotal := maxNum
		if declaredTotal > targetTotal {
			targetTotal = declaredTotal
		}
		var missing, dups []int
		for i := 1; i <= targetTotal; i++ {
			c := seen[i]
			if c == 0 {
				missing = append(missing, i)
			} else if c > 1 {
				dups = append(dups, i)
			}
		}
		complete := len(a.parts) > 0 &&
			len(missing) == 0 &&
			len(dups) == 0 &&
			len(mixedTotals) == 0 &&
			len(a.parts) == targetTotal &&
			(declaredTotal == 0 || maxNum == declaredTotal)

		uniqueData := len(seen)
		uniqueParity := len(paritySeen)
		healPossible := !complete &&
			a.hasManifest &&
			uniqueParity > 0 &&
			len(mixedTotals) == 0 &&
			len(dups) == 0 &&
			len(parityMixedTotals) == 0 &&
			len(parityDups) == 0 &&
			declaredTotal > 0 &&
			uniqueData+uniqueParity >= declaredTotal

		groups = append(groups, SliceGroup{
			BaseName:          a.base,
			Ext:               a.ext,
			SuggestedName:     suggested,
			Count:             len(a.parts),
			ExpectedCount:     declaredTotal,
			MaxNumber:         maxNum,
			TotalBytes:        totalBytes,
			Complete:          complete,
			LegacyFormat:      legacyFormat,
			HasManifest:       a.hasManifest,
			ParityCount:       uniqueParity,
			ExpectedParity:    a.expectedParity,
			HealPossible:      healPossible,
			MissingParts:      missing,
			DupParts:          dups,
			MixedTotals:       mixedTotals,
			ParityMixedTotals: parityMixedTotals,
			ParityDupParts:    parityDups,
			Parts:             a.parts,
			ParityParts:       a.parityParts,
		})
	}
	return groups, nil
}

// Restore streams remote slices directly into output.assembling (zero temp disk), verifies continuity,
// SHA-256 & MD5, automatically invokes systematic Reed-Solomon self-healing when slices are missing or
// silently corrupted (if parity shards + manifest exist), and atomically renames into req.OutputPath.
func Restore(ctx context.Context, client *rclone.Client, req RestoreRequest, onProgress func(ProgressSnapshot)) (RestoreResult, error) {
	startedAt := time.Now()
	logs := NewLogRing(180)

	emit := func(snap ProgressSnapshot) {
		snap.TaskID = req.TaskID
		snap.Kind = "restore"
		snap.Mode = "restore"
		snap.Source = req.RemoteDir
		snap.Destination = req.OutputPath
		snap.StartedAt = startedAt
		snap.UpdatedAt = time.Now()
		snap.ElapsedSec = time.Since(startedAt).Seconds()
		snap.Logs = logs.Snapshot()
		if onProgress != nil {
			onProgress(snap)
		}
	}

	fail := func(total int64, err error) (RestoreResult, error) {
		phase := "failed"
		if errors.Is(err, context.Canceled) {
			phase = "cancelled"
		}
		logs.Add("还原终止: %v", err)
		emit(ProgressSnapshot{
			Phase: phase, Active: false, TotalBytes: total,
			Message: err.Error(), Error: err.Error(),
		})
		return RestoreResult{}, err
	}

	remoteClean := strings.TrimRight(strings.TrimSpace(req.RemoteDir), "/")
	if remoteClean == "" {
		return fail(0, errors.New("未指定远端分卷目录"))
	}
	outPath := strings.TrimSpace(req.OutputPath)
	if outPath == "" {
		return fail(0, errors.New("未指定本地还原输出路径"))
	}

	emit(ProgressSnapshot{Phase: "scan", Active: true, Message: "正在查询云端分卷清单…"})
	groups, err := ListSliceGroups(ctx, client, remoteClean)
	if err != nil {
		return fail(0, err)
	}
	if len(groups) == 0 {
		return fail(0, fmt.Errorf("远端目录 %s 中没有找到任何分片文件", remoteClean))
	}

	var chosen *SliceGroup
	bn := strings.TrimSpace(req.BaseName)
	if bn != "" {
		for i := range groups {
			if groups[i].SuggestedName == bn {
				chosen = &groups[i]
				break
			}
		}
		if chosen == nil {
			var baseMatches []*SliceGroup
			for i := range groups {
				if groups[i].BaseName == bn {
					baseMatches = append(baseMatches, &groups[i])
				}
			}
			if len(baseMatches) == 1 {
				chosen = baseMatches[0]
			} else if len(baseMatches) > 1 {
				names := make([]string, len(baseMatches))
				for i, g := range baseMatches {
					names[i] = g.SuggestedName
				}
				return fail(0, fmt.Errorf("存在多个同基名不同扩展名的分卷组，请填写完整文件名（可选: %s）", strings.Join(names, ", ")))
			}
		}
		if chosen == nil {
			names := make([]string, len(groups))
			for i, g := range groups {
				names[i] = g.SuggestedName
			}
			return fail(0, fmt.Errorf("指定的分卷名 %q 不存在（可选: %s）", bn, strings.Join(names, ", ")))
		}
	} else if len(groups) == 1 {
		chosen = &groups[0]
	} else {
		names := make([]string, len(groups))
		for i, g := range groups {
			names[i] = g.SuggestedName
		}
		return fail(0, fmt.Errorf("远端目录存在多个文件的分片，请指定文件名（候选: %s）", strings.Join(names, ", ")))
	}

	// Load and strictly validate optional remote .relay.json manifest (per-shard SHA-256 & RS metadata).
	var manifest *RemoteManifest
	if chosen.HasManifest {
		if m, mErr := loadRemoteManifest(ctx, client, remoteClean, chosen.SuggestedName); mErr == nil {
			if chosen.ExpectedCount > 0 && m.DataShards != chosen.ExpectedCount {
				logs.Add("警告：远端清单数据片数(%d)与目录分片声明(%d)不一致，已忽略清单", m.DataShards, chosen.ExpectedCount)
			} else {
				manifest = m
				logs.Add("已加载远端校验清单 %s（数据片 %d，纠删片 %d，SHA-256: %s…）",
					manifestFileName(chosen.SuggestedName), m.DataShards, m.ParityShards, shortHash(m.FileSHA256))
			}
		} else {
			logs.Add("警告：读取远端校验清单失败，将按纯分片模式处理: %v", mErr)
		}
	}

	canHeal := manifest != nil && manifest.ParityShards > 0 && len(chosen.ParityParts) > 0 && len(chosen.MixedTotals) == 0 && len(chosen.DupParts) == 0
	if !chosen.Complete && !canHeal {
		if len(chosen.MixedTotals) > 0 {
			return fail(chosen.TotalBytes, fmt.Errorf("分片总片数声明冲突（%s，混杂了不同分片方案的总片数: %v），拒绝拼接，请先清理旧分片",
				chosen.SuggestedName, chosen.MixedTotals))
		}
		return fail(chosen.TotalBytes, fmt.Errorf("分片不完整且无可自愈纠删片，拒绝拼接（%s，实有 %d / 声明 %d 片，缺片: %v，重复片: %v）",
			chosen.SuggestedName, chosen.Count, chosen.ExpectedCount, chosen.MissingParts, chosen.DupParts))
	}
	if chosen.LegacyFormat && strings.TrimSpace(req.ExpectedMD5) == "" && manifest == nil {
		logs.Add("提示：该组为旧格式 *.partNNN 分片（不含总片数标记），建议填写期望 MD5/SHA-256 以防止尾部缺片")
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fail(chosen.TotalBytes, fmt.Errorf("创建输出目录失败: %w", err))
	}
	tmpOut := outPath + ".assembling"
	_ = os.Remove(tmpOut)

	outFile, err := os.Create(tmpOut)
	if err != nil {
		return fail(chosen.TotalBytes, fmt.Errorf("创建临时输出文件失败: %w", err))
	}
	cleanupTmp := true
	defer func() {
		_ = outFile.Close()
		if cleanupTmp {
			_ = os.Remove(tmpOut)
		}
	}()

	var finalHP HashPair
	var finalTotalBytes int64 = chosen.TotalBytes
	var finalPartCount int = chosen.Count
	var healed bool
	var healedParts []int

	// Path A: Missing data slices upfront -> jump directly into Reed-Solomon self-healing!
	if !chosen.Complete && canHeal {
		finalTotalBytes = manifest.TotalBytes
		finalPartCount = manifest.DataShards
		hp, hParts, hErr := restoreWithErasureHeal(ctx, client, remoteClean, chosen, manifest, outFile, nil, nil, req.StallSec, logs, emit)
		if hErr != nil {
			return fail(finalTotalBytes, hErr)
		}
		finalHP = hp
		healed = true
		healedParts = hParts
	} else {
		// Path B: Fast sequential streaming restore across all K data slices
		logs.Add("开始流式还原 %s（共 %d 片，%s）-> %s",
			chosen.SuggestedName, chosen.Count, config.FormatBytes(chosen.TotalBytes), outPath)

		tracker := NewSpeedTracker(chosen.TotalBytes, req.StallSec)
		totalMD5 := md5.New()
		totalSHA := sha256.New()
		buf := make([]byte, 1024*1024)
		lastEmit := time.Now()
		knownBad := map[int]bool{}
		verifiedLocalData := map[int]bool{}
		var fastPathErr error

		for i, part := range chosen.Parts {
			if err := ctx.Err(); err != nil {
				return fail(chosen.TotalBytes, err)
			}
			idx := i + 1
			remoteFile := remoteClean + "/" + part.Name
			logs.Add("[%d/%d] 正在拉取 %s (%s)…", idx, chosen.Count, part.Name, config.FormatBytes(part.Bytes))

			rc, err := client.OpenRemote(ctx, remoteFile)
			if err != nil {
				knownBad[i] = true
				fastPathErr = fmt.Errorf("打开分片 %s 读取流失败: %w", part.Name, err)
				break
			}

			partMD5 := md5.New()
			partSHA := sha256.New()
			var partWritten int64
			var readErr error
			for {
				n, rErr := rc.Read(buf)
				if n > 0 {
					if _, wErr := outFile.Write(buf[:n]); wErr != nil {
						readErr = wErr
						break
					}
					_, _ = totalMD5.Write(buf[:n])
					_, _ = totalSHA.Write(buf[:n])
					_, _ = partMD5.Write(buf[:n])
					_, _ = partSHA.Write(buf[:n])
					partWritten += int64(n)
					tracker.AddBytes(int64(n))

					if time.Since(lastEmit) >= 400*time.Millisecond {
						lastEmit = time.Now()
						done, pct, spd, eta, stalled := tracker.Sample()
						sp := 0.0
						if part.Bytes > 0 {
							sp = float64(partWritten) / float64(part.Bytes) * 100.0
						}
						emit(ProgressSnapshot{
							Phase: "restore", Active: true,
							TotalBytes: chosen.TotalBytes, DoneBytes: done, Percent: pct,
							SpeedBps: spd, EtaSec: eta, Stalled: stalled,
							SliceIndex: idx, SliceTotal: chosen.Count, SliceName: part.Name,
							SliceBytes: part.Bytes, SliceDone: partWritten, SlicePercent: sp,
							Message: fmt.Sprintf("正在流式还原分片 %d/%d：%s", idx, chosen.Count, part.Name),
						})
					}
				}
				if rErr == io.EOF {
					break
				}
				if rErr != nil {
					readErr = rErr
					break
				}
			}
			closeErr := rc.Close()
			if ctx.Err() != nil {
				return fail(chosen.TotalBytes, ctx.Err())
			}
			if readErr != nil || closeErr != nil || partWritten != part.Bytes {
				knownBad[i] = true
				if readErr != nil {
					fastPathErr = fmt.Errorf("分片 %s 读取/写入失败: %w", part.Name, readErr)
				} else if closeErr != nil {
					fastPathErr = fmt.Errorf("关闭分片 %s 读取流失败: %w", part.Name, closeErr)
				} else {
					fastPathErr = fmt.Errorf("分片 %s 字节数不符（期望 %d / 实得 %d），可能中途断流", part.Name, part.Bytes, partWritten)
				}
				break
			}

			gotPartSHA := hex.EncodeToString(partSHA.Sum(nil))
			if manifest != nil && i < len(manifest.DataSlices) && manifest.DataSlices[i].SHA256 != "" {
				if gotPartSHA != manifest.DataSlices[i].SHA256 {
					knownBad[i] = true
					fastPathErr = fmt.Errorf("分片 %s SHA-256 校验失败（静默损坏，期望 %s / 实得 %s）",
						part.Name, shortHash(manifest.DataSlices[i].SHA256), shortHash(gotPartSHA))
					break
				}
				if part.Name == manifest.DataSlices[i].Name && partWritten == manifest.DataSlices[i].Bytes {
					// Record this already-verified slice so RS self-healing reuses it directly from outFile!
					verifiedLocalData[i] = true
				}
			}
			logs.Add("[%d/%d] %s 完成 (sha256=%s…)", idx, chosen.Count, part.Name, shortHash(gotPartSHA))
		}

		// Automatic fallback to Reed-Solomon self-healing when an in-place slice read fails or is silently corrupted!
		if fastPathErr != nil {
			if canHeal {
				logs.Add("常规拉取发现损坏/断流（%v），自动切换至 Reed-Solomon 纠删自愈…", fastPathErr)
				finalTotalBytes = manifest.TotalBytes
				finalPartCount = manifest.DataShards
				hp, hParts, hErr := restoreWithErasureHeal(ctx, client, remoteClean, chosen, manifest, outFile, knownBad, verifiedLocalData, req.StallSec, logs, emit)
				if hErr != nil {
					return fail(finalTotalBytes, fmt.Errorf("%v；且纠删自愈失败: %w", fastPathErr, hErr))
				}
				finalHP = hp
				healed = true
				healedParts = hParts
			} else {
				return fail(chosen.TotalBytes, fastPathErr)
			}
		} else {
			if err := outFile.Sync(); err != nil {
				return fail(chosen.TotalBytes, fmt.Errorf("刷盘失败: %w", err))
			}
			finalHP = HashPair{
				MD5:    hex.EncodeToString(totalMD5.Sum(nil)),
				SHA256: hex.EncodeToString(totalSHA.Sum(nil)),
			}
		}
	}

	if err := outFile.Close(); err != nil {
		return fail(finalTotalBytes, fmt.Errorf("关闭输出文件失败: %w", err))
	}

	// Verify against remote manifest whole-file digest (if present) AND caller-supplied ExpectedMD5 / SHA-256
	if manifest != nil && manifest.FileSHA256 != "" && finalHP.SHA256 != manifest.FileSHA256 {
		return fail(finalTotalBytes, fmt.Errorf("还原文件与远端清单 SHA-256 不一致（实得 %s / 清单 %s），已拒绝覆盖目标文件", finalHP.SHA256, manifest.FileSHA256))
	}
	if err := VerifyExpectedHash(req.ExpectedMD5, finalHP.MD5, finalHP.SHA256); err != nil {
		return fail(finalTotalBytes, err)
	}
	if strings.TrimSpace(req.ExpectedMD5) != "" {
		logs.Add("期望哈希校验通过: MD5=%s | SHA-256=%s", finalHP.MD5, finalHP.SHA256)
	}

	if err := os.Rename(tmpOut, outPath); err != nil {
		return fail(finalTotalBytes, fmt.Errorf("原子替换目标文件失败: %w", err))
	}
	cleanupTmp = false

	healMsg := ""
	if healed {
		healMsg = fmt.Sprintf("（RS 自愈重建片 %v）", healedParts)
	}
	logs.Add("还原完成%s：%s (%s, md5=%s, sha256=%s, 耗时 %s)",
		healMsg, outPath, config.FormatBytes(finalTotalBytes), finalHP.MD5, finalHP.SHA256, time.Since(startedAt).Round(time.Millisecond))
	emit(ProgressSnapshot{
		Phase: "done", Active: false,
		TotalBytes: finalTotalBytes, DoneBytes: finalTotalBytes, Percent: 100,
		SliceIndex: finalPartCount, SliceTotal: finalPartCount, SlicePercent: 100,
		MD5: finalHP.MD5, SHA256: finalHP.SHA256,
		Message: fmt.Sprintf("流式还原完成%s（SHA-256: %s…）", healMsg, shortHash(finalHP.SHA256)),
	})
	return RestoreResult{
		BaseName:    chosen.BaseName,
		OutputPath:  outPath,
		PartCount:   finalPartCount,
		TotalBytes:  finalTotalBytes,
		MD5:         finalHP.MD5,
		SHA256:      finalHP.SHA256,
		Healed:      healed,
		HealedParts: healedParts,
		Elapsed:     time.Since(startedAt),
	}, nil
}
