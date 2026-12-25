package engine

import (
	"context"
	"crypto/md5"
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
	BaseName      string        `json:"base_name"`
	Ext           string        `json:"ext"`
	SuggestedName string        `json:"suggested_name"`
	Count         int           `json:"count"`
	ExpectedCount int           `json:"expected_count,omitempty"`
	MaxNumber     int           `json:"max_number"`
	TotalBytes    int64         `json:"total_bytes"`
	Complete      bool          `json:"complete"`
	LegacyFormat  bool          `json:"legacy_format,omitempty"`
	MissingParts  []int         `json:"missing_parts"`
	DupParts      []int         `json:"dup_parts"`
	MixedTotals   []int         `json:"mixed_totals,omitempty"`
	Parts         []RemoteSlice `json:"parts"`
}

type RestoreRequest struct {
	TaskID      string
	RemoteDir   string
	BaseName    string
	OutputPath  string
	ExpectedMD5 string
	StallSec    int
}

type RestoreResult struct {
	BaseName   string
	OutputPath string
	PartCount  int
	TotalBytes int64
	MD5        string
	Elapsed    time.Duration
}

// ListSliceGroups inspects remoteDir and groups *.partNNNofMMM* / *.partNNN* files
// by (BaseName + Ext) with strict continuity, tail-truncation, and mixed-plan checks.
func ListSliceGroups(ctx context.Context, client *rclone.Client, remoteDir string) ([]SliceGroup, error) {
	entries, err := client.LsfFiles(ctx, remoteDir)
	if err != nil {
		return nil, err
	}

	type acc struct {
		base  string
		ext   string
		parts []RemoteSlice
	}
	byKey := map[string]*acc{}
	for _, e := range entries {
		m := partFileRe.FindStringSubmatch(e.Path)
		if m == nil {
			continue
		}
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
		key := base + "\x00" + ext
		a, ok := byKey[key]
		if !ok {
			a = &acc{base: base, ext: ext}
			byKey[key] = a
		}
		a.parts = append(a.parts, RemoteSlice{
			Name:          e.Path,
			Number:        num,
			DeclaredTotal: declTotal,
			Bytes:         e.Size,
		})
	}

	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ai, aj := byKey[keys[i]], byKey[keys[j]]
		return (ai.base + ai.ext) < (aj.base + aj.ext)
	})

	groups := make([]SliceGroup, 0, len(keys))
	for _, key := range keys {
		a := byKey[key]
		sort.Slice(a.parts, func(i, j int) bool {
			if a.parts[i].Number != a.parts[j].Number {
				return a.parts[i].Number < a.parts[j].Number
			}
			return a.parts[i].Name < a.parts[j].Name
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
		groups = append(groups, SliceGroup{
			BaseName:      a.base,
			Ext:           a.ext,
			SuggestedName: a.base + a.ext,
			Count:         len(a.parts),
			ExpectedCount: declaredTotal,
			MaxNumber:     maxNum,
			TotalBytes:    totalBytes,
			Complete:      complete,
			LegacyFormat:  legacyFormat,
			MissingParts:  missing,
			DupParts:      dups,
			MixedTotals:   mixedTotals,
			Parts:         a.parts,
		})
	}
	return groups, nil
}

// Restore streams remote slices directly into output.assembling (zero temp disk), verifies continuity & MD5,
// and atomically renames into req.OutputPath on full success.
func Restore(ctx context.Context, client *rclone.Client, req RestoreRequest, onProgress func(ProgressSnapshot)) (RestoreResult, error) {
	startedAt := time.Now()
	logs := NewLogRing(150)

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
		return fail(0, fmt.Errorf("远端目录 %s 中没有找到任何 partNNN 分片文件", remoteClean))
	}

	var chosen *SliceGroup
	bn := strings.TrimSpace(req.BaseName)
	if bn != "" {
		// Prefer exact SuggestedName match (e.g. "backup.iso"), fall back to unambiguous BaseName match ("backup").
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

	if !chosen.Complete {
		if len(chosen.MixedTotals) > 0 {
			return fail(chosen.TotalBytes, fmt.Errorf("分片总片数声明冲突（%s，混杂了不同分片方案的总片数: %v），拒绝拼接，请先清理旧分片",
				chosen.SuggestedName, chosen.MixedTotals))
		}
		return fail(chosen.TotalBytes, fmt.Errorf("分片不完整，拒绝拼接（%s，实有 %d / 声明 %d 片，缺片: %v，重复片: %v）",
			chosen.SuggestedName, chosen.Count, chosen.ExpectedCount, chosen.MissingParts, chosen.DupParts))
	}
	if chosen.LegacyFormat && strings.TrimSpace(req.ExpectedMD5) == "" {
		logs.Add("提示：该组为旧格式 *.partNNN 分片（不含总片数标记），建议填写期望 MD5 以防止尾部缺片")
	}

	logs.Add("开始流式还原 %s（共 %d 片，%s）-> %s",
		chosen.SuggestedName, chosen.Count, config.FormatBytes(chosen.TotalBytes), outPath)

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

	tracker := NewSpeedTracker(chosen.TotalBytes, req.StallSec)
	totalHash := md5.New()
	buf := make([]byte, 1024*1024)
	lastEmit := time.Now()

	for i, part := range chosen.Parts {
		if err := ctx.Err(); err != nil {
			return fail(chosen.TotalBytes, err)
		}
		idx := i + 1
		remoteFile := remoteClean + "/" + part.Name
		logs.Add("[%d/%d] 正在拉取 %s (%s)…", idx, chosen.Count, part.Name, config.FormatBytes(part.Bytes))

		rc, err := client.OpenRemote(ctx, remoteFile)
		if err != nil {
			return fail(chosen.TotalBytes, fmt.Errorf("打开分片 %s 读取流失败: %w", part.Name, err))
		}

		partHash := md5.New()
		var partWritten int64
		var readErr error
		for {
			n, rErr := rc.Read(buf)
			if n > 0 {
				if _, wErr := outFile.Write(buf[:n]); wErr != nil {
					readErr = wErr
					break
				}
				_, _ = totalHash.Write(buf[:n])
				_, _ = partHash.Write(buf[:n])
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
		if readErr != nil {
			return fail(chosen.TotalBytes, fmt.Errorf("分片 %s 读取/写入失败: %w", part.Name, readErr))
		}
		if closeErr != nil {
			return fail(chosen.TotalBytes, fmt.Errorf("关闭分片 %s 读取流失败: %w", part.Name, closeErr))
		}
		if partWritten != part.Bytes {
			return fail(chosen.TotalBytes, fmt.Errorf("分片 %s 字节数不符（期望 %d / 实得 %d），可能中途断流", part.Name, part.Bytes, partWritten))
		}
		logs.Add("[%d/%d] %s 完成 (md5=%s)", idx, chosen.Count, part.Name, hex.EncodeToString(partHash.Sum(nil)))
	}

	if err := outFile.Sync(); err != nil {
		return fail(chosen.TotalBytes, fmt.Errorf("刷盘失败: %w", err))
	}
	if err := outFile.Close(); err != nil {
		return fail(chosen.TotalBytes, fmt.Errorf("关闭输出文件失败: %w", err))
	}

	finalMD5 := hex.EncodeToString(totalHash.Sum(nil))
	if exp := strings.ToLower(strings.TrimSpace(req.ExpectedMD5)); exp != "" {
		if finalMD5 != exp {
			return fail(chosen.TotalBytes, fmt.Errorf("还原文件 MD5 不一致（实得 %s / 期望 %s），已拒绝覆盖目标文件", finalMD5, exp))
		}
		logs.Add("完整 MD5 校验通过: %s", finalMD5)
	}

	if err := os.Rename(tmpOut, outPath); err != nil {
		return fail(chosen.TotalBytes, fmt.Errorf("原子替换目标文件失败: %w", err))
	}
	cleanupTmp = false

	logs.Add("还原完成：%s (%s, md5=%s, 耗时 %s)", outPath, config.FormatBytes(chosen.TotalBytes), finalMD5, time.Since(startedAt).Round(time.Millisecond))
	emit(ProgressSnapshot{
		Phase: "done", Active: false,
		TotalBytes: chosen.TotalBytes, DoneBytes: chosen.TotalBytes, Percent: 100,
		SliceIndex: chosen.Count, SliceTotal: chosen.Count, SlicePercent: 100,
		MD5: finalMD5, Message: fmt.Sprintf("流式还原完成（MD5: %s）", finalMD5),
	})
	return RestoreResult{
		BaseName:   chosen.BaseName,
		OutputPath: outPath,
		PartCount:  chosen.Count,
		TotalBytes: chosen.TotalBytes,
		MD5:        finalMD5,
		Elapsed:    time.Since(startedAt),
	}, nil
}
