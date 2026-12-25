package engine

import (
	"context"
	"crypto/md5"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"rclone-relay/internal/config"
	"rclone-relay/internal/rclone"
)

// UploadRequest parameterizes a single upload operation cleanly with zero hardcoded constants.
type UploadRequest struct {
	TaskID        string
	SourcePath    string
	Destination   string
	Transfer      config.TransferConfig
	LogDir        string
	ProtectedDirs []string
}

type ReceiptSlice struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	Bytes    int64  `json:"bytes"`
	MD5      string `json:"md5,omitempty"`
	Verified bool   `json:"verified,omitempty"`
	Skipped  bool   `json:"skipped"`
}

type UploadReceipt struct {
	Schema     int            `json:"schema"`
	Source     string         `json:"source"`
	FileName   string         `json:"file_name"`
	BaseName   string         `json:"base_name"`
	Dest       string         `json:"destination"`
	Mode       string         `json:"mode"`
	TotalBytes int64          `json:"total_bytes"`
	SliceSize  string         `json:"slice_size,omitempty"`
	SliceCount int            `json:"slice_count"`
	VerifyMode string         `json:"verify_mode"`
	FileMD5    string         `json:"file_md5,omitempty"`
	FinishedAt string         `json:"finished_at"`
	Slices     []ReceiptSlice `json:"slices,omitempty"`
}

type UploadResult struct {
	Mode         string
	TotalBytes   int64
	PartCount    int
	SkippedParts int
	MD5          string
	ReceiptPath  string
	DeletedLocal bool
	Elapsed      time.Duration
}

// Upload executes either direct or streaming split upload with verification and gated deletion.
func Upload(ctx context.Context, client *rclone.Client, req UploadRequest, onProgress func(ProgressSnapshot)) (UploadResult, error) {
	startedAt := time.Now()
	logs := NewLogRing(150)

	emit := func(snap ProgressSnapshot) {
		snap.TaskID = req.TaskID
		snap.Kind = "upload"
		snap.Source = req.SourcePath
		snap.Destination = req.Destination
		snap.StartedAt = startedAt
		snap.UpdatedAt = time.Now()
		snap.ElapsedSec = time.Since(startedAt).Seconds()
		snap.Logs = logs.Snapshot()
		if onProgress != nil {
			onProgress(snap)
		}
	}

	fail := func(mode string, total int64, err error) (UploadResult, error) {
		phase := "failed"
		if errors.Is(err, context.Canceled) {
			phase = "cancelled"
		}
		logs.Add("任务终止: %v", err)
		emit(ProgressSnapshot{
			Mode:       mode,
			Phase:      phase,
			Active:     false,
			TotalBytes: total,
			Message:    err.Error(),
			Error:      err.Error(),
		})
		return UploadResult{}, err
	}

	// Validate source path and prevent accidentally uploading sensitive program/key files.
	srcAbs, err := filepath.Abs(strings.TrimSpace(req.SourcePath))
	if err != nil {
		return fail("direct", 0, fmt.Errorf("无效的源路径: %w", err))
	}
	info, err := os.Stat(srcAbs)
	if err != nil {
		return fail("direct", 0, fmt.Errorf("源文件不存在: %w", err))
	}
	if info.IsDir() {
		return fail("direct", 0, errors.New("当前引擎以单文件为单位传输（适合大镜像/归档文件），不支持直接选择目录"))
	}
	if err := checkSourceAllowedForUpload(srcAbs, req.ProtectedDirs); err != nil {
		return fail("direct", 0, err)
	}

	dest := strings.TrimRight(strings.TrimSpace(req.Destination), "/")
	if dest == "" || !strings.Contains(dest, ":") {
		return fail("direct", info.Size(), errors.New("目标位置格式无效（应为 remote:path）"))
	}
	colon := strings.IndexByte(dest, ':')
	if strings.Trim(dest[colon+1:], "/") == "" {
		return fail("direct", info.Size(), fmt.Errorf("禁止直接上传到远端根目录: %s", dest))
	}

	plan, err := BuildSlicePlan(srcAbs, info.Size(), req.Transfer)
	if err != nil {
		return fail("direct", info.Size(), err)
	}

	mode := "direct"
	if plan.UseSlice {
		mode = "slice"
	}
	logs.Add("源: %s (%s) -> %s | 模式: %s | 校验: %s | 限速: %s",
		srcAbs, config.FormatBytes(plan.TotalBytes), dest, mode, req.Transfer.VerifyMode,
		fallbackStr(client.BandwidthLimit, "不限速"))
	logs.Add("分片决策: %s", plan.Reason)

	emit(ProgressSnapshot{
		Mode:       mode,
		Phase:      "scan",
		Active:     true,
		TotalBytes: plan.TotalBytes,
		SliceTotal: plan.PartCount,
		Message:    plan.Reason,
	})

	if plan.UseSlice {
		return uploadSliced(ctx, client, req, plan, startedAt, logs, emit, fail)
	}
	return uploadDirect(ctx, client, req, plan, startedAt, logs, emit, fail)
}

// checkSourceAllowedForUpload blocks uploading the running binary, active rclone.conf,
// config/profile/log/cache/OpenList internals, or rclone.conf files inside protected dirs,
// while still allowing a portable single-exe user to place the binary next to backup files.
func checkSourceAllowedForUpload(srcAbs string, protectedDirs []string) error {
	if exe, err := os.Executable(); err == nil && rclone.SamePath(srcAbs, exe) {
		return fmt.Errorf("禁止上传程序自身可执行文件: %s", srcAbs)
	}
	if loadedConf, _, _ := rclone.ActiveSession().Info(); loadedConf != "" && rclone.SamePath(srcAbs, loadedConf) {
		return fmt.Errorf("禁止上传当前正在使用的 rclone.conf 密钥文件: %s", srcAbs)
	}
	sensitiveSubdirs := []string{"config", "profiles", "logs", ".cache", "OpenList", ".git", "bin", "dist"}
	for _, pd := range protectedDirs {
		if strings.TrimSpace(pd) == "" {
			continue
		}
		pdAbs, err := filepath.Abs(pd)
		if err != nil || !sameOrInside(srcAbs, pdAbs) {
			continue
		}
		for _, sub := range sensitiveSubdirs {
			if sameOrInside(srcAbs, filepath.Join(pdAbs, sub)) {
				return fmt.Errorf("禁止上传程序敏感目录 (%s) 内的文件: %s", sub, srcAbs)
			}
		}
		lowBase := strings.ToLower(filepath.Base(srcAbs))
		if lowBase == "rclone.conf" || strings.HasSuffix(lowBase, ".conf") {
			if isConf, _ := rclone.LooksLikeRcloneConf(srcAbs); isConf {
				return fmt.Errorf("禁止上传程序目录内的 rclone 密钥配置文件: %s", srcAbs)
			}
		}
	}
	return nil
}

func uploadSliced(
	ctx context.Context,
	client *rclone.Client,
	req UploadRequest,
	plan SlicePlan,
	startedAt time.Time,
	logs *LogRing,
	emit func(ProgressSnapshot),
	fail func(string, int64, error) (UploadResult, error),
) (UploadResult, error) {
	dest := strings.TrimRight(req.Destination, "/")
	existing := map[string]int64{}

	// Inspect remote directory for resume & conflicting slice plans of the exact same file (BaseName+Ext).
	entries, listErr := client.LsfFiles(ctx, dest)
	if listErr != nil {
		if req.Transfer.Resume {
			logs.Add("警告：列举远端已有分片失败（将关闭跳过并全量上传）: %v", listErr)
		}
	} else {
		var conflicts []string
		for _, e := range entries {
			m := partFileRe.FindStringSubmatch(e.Path)
			if m == nil {
				continue
			}
			if m[1] != plan.BaseName || m[4] != plan.Ext {
				continue
			}
			declTotal := 0
			if m[3] != "" {
				declTotal, _ = strconv.Atoi(m[3])
			}
			if declTotal != plan.PartCount {
				conflicts = append(conflicts, e.Path)
				continue
			}
			existing[e.Path] = e.Size
		}
		if len(conflicts) > 0 {
			sample := conflicts[0]
			if len(conflicts) > 1 {
				sample = fmt.Sprintf("%s 等 %d 个旧分片", conflicts[0], len(conflicts))
			}
			return fail("slice", plan.TotalBytes, fmt.Errorf(
				"云端目录 %s 已存在同名文件的不同分片方案（%s，本次计划为 %d 片），为防混拼损坏已中止；请清理旧分片、改回原分片大小或更换目标目录",
				dest, sample, plan.PartCount))
		}
		if req.Transfer.Resume {
			logs.Add("断点续传检查：远端已有 %d 个同方案分片", len(existing))
		}
	}

	// Load prior progressive receipt (same dest, file size, and slice count) for instant hash-verified resume.
	priorVerified := loadPriorVerifiedSlices(req.LogDir, plan, dest)

	file, err := os.Open(plan.SourcePath)
	if err != nil {
		return fail("slice", plan.TotalBytes, fmt.Errorf("打开源文件失败: %w", err))
	}
	defer file.Close()

	tracker := NewSpeedTracker(plan.TotalBytes, req.Transfer.StallSeconds)
	receiptSlices := make([]ReceiptSlice, 0, len(plan.Parts))
	fullHash := md5.New()
	var skipped int
	var completedBytes int64

	persistProgressiveReceipt := func(fileMD5 string) string {
		return writeUploadReceipt(req.LogDir, UploadReceipt{
			Schema:     2,
			Source:     plan.SourcePath,
			FileName:   plan.FileName,
			BaseName:   plan.BaseName,
			Dest:       dest,
			Mode:       "slice",
			TotalBytes: plan.TotalBytes,
			SliceSize:  req.Transfer.SliceSize,
			SliceCount: plan.PartCount,
			VerifyMode: req.Transfer.VerifyMode,
			FileMD5:    fileMD5,
			FinishedAt: time.Now().Format(time.RFC3339),
			Slices:     receiptSlices,
		})
	}

	for _, part := range plan.Parts {
		if err := ctx.Err(); err != nil {
			return fail("slice", plan.TotalBytes, err)
		}

		remoteFile := dest + "/" + part.Name
		fullHashAlreadyFed := false

		// Resume skip check: size + (in full verify mode) strict hash verification.
		if req.Transfer.Resume {
			if remoteSz, ok := existing[part.Name]; ok {
				if remoteSz == part.Length {
					localPartMD5, hErr := hashSectionInto(ctx, file, part.Offset, part.Length, fullHash)
					if hErr != nil {
						return fail("slice", plan.TotalBytes, fmt.Errorf("计算本地分片 %s 哈希失败: %w", part.Name, hErr))
					}
					fullHashAlreadyFed = true

					canSkip := true
					verifiedSkip := false
					skipReason := "大小一致"

					if req.Transfer.VerifyMode == "full" {
						remoteMD5, _ := client.RemoteMD5(ctx, remoteFile)
						switch {
						case remoteMD5 != "":
							if remoteMD5 == localPartMD5 {
								verifiedSkip = true
								skipReason = "大小与远端 MD5 一致"
							} else {
								canSkip = false
								logs.Add("[%d/%d] %s 远端 MD5 不一致（本地 %s / 云端 %s），将重传",
									part.Index, plan.PartCount, part.Name, localPartMD5, remoteMD5)
							}
						case priorVerified[part.Name] == localPartMD5:
							verifiedSkip = true
							skipReason = "大小与本地已校验回执 MD5 一致"
						default:
							done, pct, _, _, _ := tracker.Sample()
							emit(ProgressSnapshot{
								Mode: "slice", Phase: "verify", Active: true,
								TotalBytes: plan.TotalBytes, DoneBytes: done, Percent: pct,
								SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
								SliceBytes: part.Length, SliceDone: part.Length, SlicePercent: 100,
								SkippedSlices: skipped,
								Message:       fmt.Sprintf("正在回读核验已有分片 %d/%d：%s", part.Index, plan.PartCount, part.Name),
							})
							streamMD5, sErr := StreamRemoteMD5(ctx, client, remoteFile)
							if sErr == nil && streamMD5 == localPartMD5 {
								verifiedSkip = true
								skipReason = "大小与回读 MD5 一致"
							} else {
								canSkip = false
								if sErr != nil {
									logs.Add("[%d/%d] %s 回读核验失败（%v），将重传", part.Index, plan.PartCount, part.Name, sErr)
								} else {
									logs.Add("[%d/%d] %s 回读 MD5 不一致（本地 %s / 云端 %s），将重传",
										part.Index, plan.PartCount, part.Name, localPartMD5, streamMD5)
								}
							}
						}
					}

					if canSkip {
						skipped++
						completedBytes += part.Length
						tracker.SetDoneBytes(completedBytes)
						receiptSlices = append(receiptSlices, ReceiptSlice{
							Index:    part.Index,
							Name:     part.Name,
							Bytes:    part.Length,
							MD5:      localPartMD5,
							Verified: verifiedSkip,
							Skipped:  true,
						})
						_ = persistProgressiveReceipt("")
						logs.Add("[%d/%d] %s 跳过（%s: %s, md5=%s）",
							part.Index, plan.PartCount, part.Name, skipReason, config.FormatBytes(part.Length), localPartMD5)
						done, pct, spd, eta, stalled := tracker.Sample()
						emit(ProgressSnapshot{
							Mode: "slice", Phase: "slice", Active: true,
							TotalBytes: plan.TotalBytes, DoneBytes: done, Percent: pct,
							SpeedBps: spd, EtaSec: eta, Stalled: stalled,
							SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
							SliceBytes: part.Length, SliceDone: part.Length, SlicePercent: 100,
							SkippedSlices: skipped,
							Message:       fmt.Sprintf("分片 %d/%d 已存在（%s），跳过", part.Index, plan.PartCount, skipReason),
						})
						continue
					}
				} else {
					logs.Add("[%d/%d] %s 大小不符（云端 %d / 应为 %d），将重传", part.Index, plan.PartCount, part.Name, remoteSz, part.Length)
				}
			}
		}

		// Emit initial 0% slice status before starting rcat (handles tiny/fast slices deterministically).
		{
			done, pct, spd, eta, stalled := tracker.Sample()
			emit(ProgressSnapshot{
				Mode: "slice", Phase: "slice", Active: true,
				TotalBytes: plan.TotalBytes, DoneBytes: done, Percent: pct,
				SpeedBps: spd, EtaSec: eta, Stalled: stalled,
				SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
				SliceBytes: part.Length, SliceDone: 0, SlicePercent: 0,
				SkippedSlices: skipped,
				Message:       fmt.Sprintf("正在上传分片 %d/%d：%s", part.Index, plan.PartCount, part.Name),
			})
		}

		var hashSink hash.Hash
		if !fullHashAlreadyFed {
			hashSink = fullHash
		}

		partStart := time.Now()
		partMD5, err := streamUploadPart(ctx, client, file, part, remoteFile, tracker, hashSink, func(partDone int64) {
			done, pct, spd, eta, stalled := tracker.Sample()
			sp := 0.0
			if part.Length > 0 {
				sp = float64(partDone) / float64(part.Length) * 100.0
			}
			emit(ProgressSnapshot{
				Mode: "slice", Phase: "slice", Active: true,
				TotalBytes: plan.TotalBytes, DoneBytes: done, Percent: pct,
				SpeedBps: spd, EtaSec: eta, Stalled: stalled,
				SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
				SliceBytes: part.Length, SliceDone: partDone, SlicePercent: sp,
				SkippedSlices: skipped,
				Message:       fmt.Sprintf("正在上传分片 %d/%d：%s", part.Index, plan.PartCount, part.Name),
			})
		})
		if err != nil {
			return fail("slice", plan.TotalBytes, fmt.Errorf("分片 %s 上传失败（本地源文件未改动，重跑可续传）: %w", part.Name, err))
		}

		// Per-slice verification
		verified := false
		switch req.Transfer.VerifyMode {
		case "full":
			done, pct, _, _, _ := tracker.Sample()
			emit(ProgressSnapshot{
				Mode: "slice", Phase: "verify", Active: true,
				TotalBytes: plan.TotalBytes, DoneBytes: done, Percent: pct,
				SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
				SliceBytes: part.Length, SliceDone: part.Length, SlicePercent: 100,
				SkippedSlices: skipped,
				Message:       fmt.Sprintf("正在回读校验分片 %d/%d：%s", part.Index, plan.PartCount, part.Name),
			})
			remoteMD5, vErr := verifyRemoteSliceMD5(ctx, client, remoteFile)
			if vErr != nil {
				return fail("slice", plan.TotalBytes, fmt.Errorf("分片 %s 校验失败（未删本地）: %w", part.Name, vErr))
			}
			if remoteMD5 != partMD5 {
				return fail("slice", plan.TotalBytes, fmt.Errorf("分片 %s 内容校验不通过（本地 %s / 云端 %s），未删除本地文件", part.Name, partMD5, remoteMD5))
			}
			verified = true
			logs.Add("[%d/%d] %s 上传并校验通过 (md5=%s, %.1fs)", part.Index, plan.PartCount, part.Name, partMD5, time.Since(partStart).Seconds())
		case "quick":
			entries, lErr := client.LsfFiles(ctx, dest)
			if lErr != nil {
				return fail("slice", plan.TotalBytes, fmt.Errorf("分片 %s 快速校验失败: %w", part.Name, lErr))
			}
			matched := false
			for _, e := range entries {
				if e.Path == part.Name && e.Size == part.Length {
					matched = true
					break
				}
			}
			if !matched {
				return fail("slice", plan.TotalBytes, fmt.Errorf("分片 %s 快速校验不通过（云端缺失或大小不符）", part.Name))
			}
			logs.Add("[%d/%d] %s 上传并快速校验通过 (%.1fs)", part.Index, plan.PartCount, part.Name, time.Since(partStart).Seconds())
		default:
			logs.Add("[%d/%d] %s 上传完成 (未校验, %.1fs)", part.Index, plan.PartCount, part.Name, time.Since(partStart).Seconds())
		}

		completedBytes += part.Length
		tracker.SetDoneBytes(completedBytes)
		receiptSlices = append(receiptSlices, ReceiptSlice{
			Index:    part.Index,
			Name:     part.Name,
			Bytes:    part.Length,
			MD5:      partMD5,
			Verified: verified,
			Skipped:  false,
		})
		_ = persistProgressiveReceipt("")
	}

	fileMD5 := hex.EncodeToString(fullHash.Sum(nil))
	receiptPath := persistProgressiveReceipt(fileMD5)
	if receiptPath != "" {
		logs.Add("本地上传回执已写入: %s (完整 MD5: %s)", receiptPath, fileMD5)
	}

	deleted := false
	if req.Transfer.DeleteLocal {
		emit(ProgressSnapshot{
			Mode: "slice", Phase: "delete", Active: true,
			TotalBytes: plan.TotalBytes, DoneBytes: plan.TotalBytes, Percent: 100,
			SliceIndex: plan.PartCount, SliceTotal: plan.PartCount, SkippedSlices: skipped,
			MD5:     fileMD5,
			Message: "所有分片校验通过，正在经安全闸门删除本地源文件…",
		})
		if err := RemoveLocalGated(plan.SourcePath, req.ProtectedDirs...); err != nil {
			return fail("slice", plan.TotalBytes, err)
		}
		deleted = true
		logs.Add("已通过安全闸门删除本地源文件: %s", plan.SourcePath)
	}

	logs.Add("分卷上传全部完成：共 %d 片（跳过 %d 片），完整 MD5: %s，耗时 %s",
		plan.PartCount, skipped, fileMD5, time.Since(startedAt).Round(time.Millisecond))
	emit(ProgressSnapshot{
		Mode: "slice", Phase: "done", Active: false,
		TotalBytes: plan.TotalBytes, DoneBytes: plan.TotalBytes, Percent: 100,
		SliceIndex: plan.PartCount, SliceTotal: plan.PartCount, SlicePercent: 100,
		SkippedSlices: skipped, MD5: fileMD5, ReceiptPath: receiptPath,
		Message: fmt.Sprintf("分卷上传完成（共 %d 片，跳过 %d 片，MD5: %s）", plan.PartCount, skipped, fileMD5),
	})
	return UploadResult{
		Mode:         "slice",
		TotalBytes:   plan.TotalBytes,
		PartCount:    plan.PartCount,
		SkippedParts: skipped,
		MD5:          fileMD5,
		ReceiptPath:  receiptPath,
		DeletedLocal: deleted,
		Elapsed:      time.Since(startedAt),
	}, nil
}

type sectionHashReader struct {
	sec      *io.SectionReader
	h        hash.Hash
	fullHash hash.Hash
	done     *atomic.Int64
	tracker  *SpeedTracker
}

func (r *sectionHashReader) Read(p []byte) (int, error) {
	n, err := r.sec.Read(p)
	if n > 0 {
		_, _ = r.h.Write(p[:n])
		if r.fullHash != nil {
			_, _ = r.fullHash.Write(p[:n])
		}
		r.done.Add(int64(n))
		r.tracker.AddBytes(int64(n))
	}
	return n, err
}

func hashSectionInto(ctx context.Context, file *os.File, offset, length int64, fullHash hash.Hash) (string, error) {
	sec := io.NewSectionReader(file, offset, length)
	partH := md5.New()
	buf := make([]byte, 1024*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := sec.Read(buf)
		if n > 0 {
			_, _ = partH.Write(buf[:n])
			if fullHash != nil {
				_, _ = fullHash.Write(buf[:n])
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(partH.Sum(nil)), nil
}

func computeLocalFileMD5(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	buf := make([]byte, 1024*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// streamUploadPart reads [part.Offset, part.Offset+part.Length) via SectionReader (impossible to mis-seek),
// computes MD5 on the fly (plus optional running fullHash with rollback-safe state checkpointing),
// and streams directly into embedded rclone RcatSize with zero temp disk and zero subprocess.
func streamUploadPart(
	ctx context.Context,
	client *rclone.Client,
	file *os.File,
	part SlicePart,
	remoteFile string,
	tracker *SpeedTracker,
	fullHash hash.Hash,
	onTick func(partDone int64),
) (string, error) {
	var partDone atomic.Int64
	tickDone := make(chan struct{})
	go func() {
		tk := time.NewTicker(400 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-tickDone:
				return
			case <-ctx.Done():
				return
			case <-tk.C:
				if onTick != nil {
					onTick(partDone.Load())
				}
			}
		}
	}()
	defer close(tickDone)

	modTime := time.Now()
	if fi, err := file.Stat(); err == nil {
		modTime = fi.ModTime()
	}

	var fullHashSnapshot []byte
	if fullHash != nil {
		if bm, ok := fullHash.(encoding.BinaryMarshaler); ok {
			fullHashSnapshot, _ = bm.MarshalBinary()
		}
	}

	attempts := maxInt(1, client.Retries)
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		prev := partDone.Swap(0)
		if prev > 0 {
			tracker.SubBytes(prev)
		}
		if fullHash != nil && len(fullHashSnapshot) > 0 {
			if bu, ok := fullHash.(encoding.BinaryUnmarshaler); ok {
				_ = bu.UnmarshalBinary(fullHashSnapshot)
			}
		}
		h := md5.New()
		reader := &sectionHashReader{
			sec:      io.NewSectionReader(file, part.Offset, part.Length),
			h:        h,
			fullHash: fullHash,
			done:     &partDone,
			tracker:  tracker,
		}
		err := client.RcatStream(ctx, remoteFile, reader, part.Length, modTime)
		if err == nil {
			if partDone.Load() != part.Length {
				lastErr = fmt.Errorf("实际发送字节数不符（期望 %d / 实发 %d）", part.Length, partDone.Load())
			} else {
				return hex.EncodeToString(h.Sum(nil)), nil
			}
		} else {
			lastErr = err
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if attempt+1 < attempts {
			wait := time.Duration(minInt(10, attempt+1)) * time.Second
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	return "", fmt.Errorf("流式分片上传失败: %w", lastErr)
}

// verifyRemoteSliceMD5 uses two-stage verification: fast remote MD5 hash, falling back to in-process streaming readback MD5.
func verifyRemoteSliceMD5(ctx context.Context, client *rclone.Client, remoteFile string) (string, error) {
	if digest, err := client.RemoteMD5(ctx, remoteFile); err == nil && digest != "" {
		return digest, nil
	}
	return StreamRemoteMD5(ctx, client, remoteFile)
}

// StreamRemoteMD5 streams the remote object directly into MD5 in-process with zero local temp disk.
func StreamRemoteMD5(ctx context.Context, client *rclone.Client, remoteFile string) (string, error) {
	rc, err := client.OpenRemote(ctx, remoteFile)
	if err != nil {
		return "", fmt.Errorf("打开云端回读流失败: %w", err)
	}
	defer rc.Close()

	h := md5.New()
	buf := make([]byte, 1024*1024)
	if _, err := io.CopyBuffer(h, rc, buf); err != nil {
		return "", fmt.Errorf("回读流中断: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func uploadDirect(
	ctx context.Context,
	client *rclone.Client,
	req UploadRequest,
	plan SlicePlan,
	startedAt time.Time,
	logs *LogRing,
	emit func(ProgressSnapshot),
	fail func(string, int64, error) (UploadResult, error),
) (UploadResult, error) {
	dest := strings.TrimRight(req.Destination, "/")
	tracker := NewSpeedTracker(plan.TotalBytes, req.Transfer.StallSeconds)

	copyErr := client.CopyFile(ctx, plan.SourcePath, dest, func(raw int64) {
		if raw > plan.TotalBytes {
			raw = plan.TotalBytes
		}
		tracker.SetDoneBytes(raw)
		done, pct, spd, eta, stalled := tracker.Sample()
		emit(ProgressSnapshot{
			Mode: "direct", Phase: "transfer", Active: true,
			TotalBytes: plan.TotalBytes, DoneBytes: done, Percent: pct,
			SpeedBps: spd, EtaSec: eta, Stalled: stalled,
			Message: fmt.Sprintf("正在直传：%s", plan.FileName),
		})
	})
	if ctx.Err() != nil {
		return fail("direct", plan.TotalBytes, ctx.Err())
	}
	if copyErr != nil {
		return fail("direct", plan.TotalBytes, fmt.Errorf("直传失败: %w", copyErr))
	}
	tracker.SetDoneBytes(plan.TotalBytes)
	logs.Add("直传完成: %s", plan.FileName)

	// Verification
	if req.Transfer.VerifyMode != "none" {
		emit(ProgressSnapshot{
			Mode: "direct", Phase: "verify", Active: true,
			TotalBytes: plan.TotalBytes, DoneBytes: plan.TotalBytes, Percent: 100,
			Message: fmt.Sprintf("正在校验 (%s)：%s", req.Transfer.VerifyMode, plan.FileName),
		})
		if vErr := client.VerifyFile(ctx, plan.SourcePath, dest, req.Transfer.VerifyMode); vErr != nil {
			return fail("direct", plan.TotalBytes, fmt.Errorf("校验不通过（未删除本地文件）: %w", vErr))
		}
		logs.Add("校验通过 (%s): %s", req.Transfer.VerifyMode, plan.FileName)
	}

	// Compute whole-file MD5 for the local receipt before any gated deletion.
	fileMD5, _ := computeLocalFileMD5(ctx, plan.SourcePath)
	receiptPath := writeUploadReceipt(req.LogDir, UploadReceipt{
		Schema:     2,
		Source:     plan.SourcePath,
		FileName:   plan.FileName,
		BaseName:   plan.BaseName,
		Dest:       dest,
		Mode:       "direct",
		TotalBytes: plan.TotalBytes,
		SliceCount: 1,
		VerifyMode: req.Transfer.VerifyMode,
		FileMD5:    fileMD5,
		FinishedAt: time.Now().Format(time.RFC3339),
	})
	if receiptPath != "" {
		logs.Add("本地上传回执已写入: %s (完整 MD5: %s)", receiptPath, fileMD5)
	}

	deleted := false
	if req.Transfer.DeleteLocal {
		emit(ProgressSnapshot{
			Mode: "direct", Phase: "delete", Active: true,
			TotalBytes: plan.TotalBytes, DoneBytes: plan.TotalBytes, Percent: 100,
			MD5:     fileMD5,
			Message: "校验通过，正在经安全闸门删除本地源文件…",
		})
		if err := RemoveLocalGated(plan.SourcePath, req.ProtectedDirs...); err != nil {
			return fail("direct", plan.TotalBytes, err)
		}
		deleted = true
		logs.Add("已通过安全闸门删除本地源文件: %s", plan.SourcePath)
	}

	logs.Add("直传任务全部完成，完整 MD5: %s，耗时 %s", fileMD5, time.Since(startedAt).Round(time.Millisecond))
	emit(ProgressSnapshot{
		Mode: "direct", Phase: "done", Active: false,
		TotalBytes: plan.TotalBytes, DoneBytes: plan.TotalBytes, Percent: 100,
		MD5:         fileMD5,
		ReceiptPath: receiptPath,
		Message:     fmt.Sprintf("上传完成（MD5: %s）", fileMD5),
	})
	return UploadResult{
		Mode:         "direct",
		TotalBytes:   plan.TotalBytes,
		PartCount:    1,
		MD5:          fileMD5,
		ReceiptPath:  receiptPath,
		DeletedLocal: deleted,
		Elapsed:      time.Since(startedAt),
	}, nil
}

func receiptFilePath(logDir, fileName string) string {
	safe := strings.NewReplacer(`/`, "_", `\`, "_", `:`, "_").Replace(strings.TrimSpace(fileName))
	if safe == "" {
		safe = "upload"
	}
	return filepath.Join(logDir, "receipts", safe+".receipt.json")
}

func loadPriorVerifiedSlices(logDir string, plan SlicePlan, dest string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(logDir) == "" {
		return out
	}
	raw, err := os.ReadFile(receiptFilePath(logDir, plan.FileName))
	if err != nil {
		return out
	}
	var prev UploadReceipt
	if err := json.Unmarshal(raw, &prev); err != nil {
		return out
	}
	if prev.Dest != dest || prev.TotalBytes != plan.TotalBytes || prev.SliceCount != plan.PartCount {
		return out
	}
	for _, s := range prev.Slices {
		if s.Verified && s.MD5 != "" {
			out[s.Name] = s.MD5
		}
	}
	return out
}

func writeUploadReceipt(logDir string, rcpt UploadReceipt) string {
	if strings.TrimSpace(logDir) == "" {
		return ""
	}
	name := rcpt.FileName
	if name == "" {
		name = rcpt.BaseName
	}
	p := receiptFilePath(logDir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return ""
	}
	data, err := json.MarshalIndent(rcpt, "", "  ")
	if err != nil {
		return ""
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return ""
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return ""
	}
	return p
}

func fallbackStr(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
