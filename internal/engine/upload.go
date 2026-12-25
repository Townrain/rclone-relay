package engine

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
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
	SHA256   string `json:"sha256,omitempty"`
	Verified bool   `json:"verified,omitempty"`
	Skipped  bool   `json:"skipped"`
}

type UploadReceipt struct {
	Schema       int            `json:"schema"`
	Source       string         `json:"source"`
	FileName     string         `json:"file_name"`
	BaseName     string         `json:"base_name"`
	Dest         string         `json:"destination"`
	Mode         string         `json:"mode"`
	TotalBytes   int64          `json:"total_bytes"`
	SliceSize    string         `json:"slice_size,omitempty"`
	SliceCount   int            `json:"slice_count"`
	ParityShards int            `json:"parity_shards,omitempty"`
	VerifyMode   string         `json:"verify_mode"`
	FileMD5      string         `json:"file_md5,omitempty"`
	FileSHA256   string         `json:"file_sha256,omitempty"`
	FinishedAt   string         `json:"finished_at"`
	Slices       []ReceiptSlice `json:"slices,omitempty"`
	ParitySlices []ReceiptSlice `json:"parity_slices,omitempty"`
}

type UploadResult struct {
	Mode         string
	TotalBytes   int64
	PartCount    int
	ParityCount  int
	SkippedParts int
	MD5          string
	SHA256       string
	ReceiptPath  string
	DeletedLocal bool
	Elapsed      time.Duration
}

// Upload executes either direct or streaming split upload with verification, optional RS parity, and gated deletion.
func Upload(ctx context.Context, client *rclone.Client, req UploadRequest, onProgress func(ProgressSnapshot)) (UploadResult, error) {
	startedAt := time.Now()
	logs := NewLogRing(180)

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

	// Enforce safety invariant even if Upload() is invoked programmatically without Profile.Validate().
	verifyMode := strings.ToLower(strings.TrimSpace(req.Transfer.VerifyMode))
	if verifyMode == "" {
		verifyMode = "full"
	}
	req.Transfer.VerifyMode = verifyMode
	if req.Transfer.DeleteLocal && verifyMode == "none" {
		return fail("direct", 0, errors.New("启用「校验通过后删除本地源文件」时，不允许将校验档位设为 none（不校验）"))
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
	totalPlannedBytes := plan.TotalBytes
	for _, pp := range plan.ParityParts {
		totalPlannedBytes += pp.Length
	}
	logs.Add("源: %s (%s) -> %s | 模式: %s | 校验: %s | 纠删冗余: %d 片 | 限速: %s",
		srcAbs, config.FormatBytes(plan.TotalBytes), dest, mode, req.Transfer.VerifyMode,
		plan.ParityShards, fallbackStr(client.BandwidthLimit, "不限速"))
	logs.Add("分片决策: %s", plan.Reason)

	emit(ProgressSnapshot{
		Mode:       mode,
		Phase:      "scan",
		Active:     true,
		TotalBytes: totalPlannedBytes,
		SliceTotal: plan.PartCount + plan.ParityShards,
		Message:    plan.Reason,
	})

	if plan.UseSlice {
		return uploadSliced(ctx, client, req, plan, totalPlannedBytes, startedAt, logs, emit, fail)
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
	totalPlannedBytes int64,
	startedAt time.Time,
	logs *LogRing,
	emit func(ProgressSnapshot),
	fail func(string, int64, error) (UploadResult, error),
) (UploadResult, error) {
	dest := strings.TrimRight(req.Destination, "/")
	existing := map[string]int64{}
	existingParity := map[string]int64{}

	// Inspect remote directory for resume & conflicting slice/parity plans of the exact same file.
	entries, listErr := client.LsfFiles(ctx, dest)
	if listErr != nil {
		if req.Transfer.Resume {
			logs.Add("警告：列举远端已有分片失败（将关闭跳过并全量上传）: %v", listErr)
		}
	} else {
		var conflicts []string
		var parityConflicts []string
		var staleParityCount int
		for _, e := range entries {
			if m := partFileRe.FindStringSubmatch(e.Path); m != nil {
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
				continue
			}
			if pm := parityFileRe.FindStringSubmatch(e.Path); pm != nil && pm[1] == plan.FileName {
				pTot, _ := strconv.Atoi(pm[3])
				if plan.ParityShards > 0 {
					if pTot != plan.ParityShards {
						parityConflicts = append(parityConflicts, e.Path)
						continue
					}
					existingParity[e.Path] = e.Size
				} else {
					staleParityCount++
				}
			}
		}
		if len(conflicts) > 0 {
			sample := conflicts[0]
			if len(conflicts) > 1 {
				sample = fmt.Sprintf("%s 等 %d 个旧分片", conflicts[0], len(conflicts))
			}
			return fail("slice", totalPlannedBytes, fmt.Errorf(
				"云端目录 %s 已存在同名文件的不同分片方案（%s，本次计划为 %d 片），为防混拼损坏已中止；请清理旧分片、改回原分片大小或更换目标目录",
				dest, sample, plan.PartCount))
		}
		if len(parityConflicts) > 0 {
			sample := parityConflicts[0]
			if len(parityConflicts) > 1 {
				sample = fmt.Sprintf("%s 等 %d 个旧纠删片", parityConflicts[0], len(parityConflicts))
			}
			return fail("slice", totalPlannedBytes, fmt.Errorf(
				"云端目录 %s 已存在同名文件的不同纠删冗余方案（%s，本次计划为 %d 个校验片），为防冗余混淆已中止；请先清理旧 .parity*.rs 文件或改回原冗余片数",
				dest, sample, plan.ParityShards))
		}
		if staleParityCount > 0 {
			logs.Add("提示：远端目录存在 %d 个旧纠删校验片（*.parity*.rs），本次未启用纠删冗余；若源文件内容已变更请清理旧校验片", staleParityCount)
		}
		if req.Transfer.Resume {
			logs.Add("断点续传检查：远端已有 %d 个同方案数据分片、%d 个纠删校验片", len(existing), len(existingParity))
		}
	}

	// Load prior FULL-verified digests ONLY (never blindly trust unverified quick/none runs!).
	localPrev := loadLocalReceipt(req.LogDir, plan, dest)
	priorFullVerified := map[string]HashPair{}
	if localPrev != nil && strings.EqualFold(localPrev.VerifyMode, "full") {
		for _, s := range localPrev.Slices {
			if s.Verified && (s.MD5 != "" || s.SHA256 != "") {
				priorFullVerified[s.Name] = HashPair{MD5: s.MD5, SHA256: s.SHA256}
			}
		}
		for _, s := range localPrev.ParitySlices {
			if s.Verified && (s.MD5 != "" || s.SHA256 != "") {
				priorFullVerified[s.Name] = HashPair{MD5: s.MD5, SHA256: s.SHA256}
			}
		}
	}

	var rmPrev *RemoteManifest
	if m, mErr := loadRemoteManifest(ctx, client, dest, plan.FileName); mErr == nil &&
		m.TotalBytes == plan.TotalBytes && m.DataShards == plan.PartCount {
		rmPrev = m
		if strings.EqualFold(m.VerifyMode, "full") {
			for _, s := range m.DataSlices {
				if s.Verified && (s.MD5 != "" || s.SHA256 != "") {
					if _, ok := priorFullVerified[s.Name]; !ok {
						priorFullVerified[s.Name] = HashPair{MD5: s.MD5, SHA256: s.SHA256}
					}
				}
			}
			for _, s := range m.ParitySlices {
				if s.Verified && (s.MD5 != "" || s.SHA256 != "") {
					if _, ok := priorFullVerified[s.Name]; !ok {
						priorFullVerified[s.Name] = HashPair{MD5: s.MD5, SHA256: s.SHA256}
					}
				}
			}
		}
	}

	file, err := os.Open(plan.SourcePath)
	if err != nil {
		return fail("slice", totalPlannedBytes, fmt.Errorf("打开源文件失败: %w", err))
	}
	defer file.Close()

	modTime := time.Now()
	if fi, stErr := file.Stat(); stErr == nil {
		modTime = fi.ModTime()
	}

	tracker := NewSpeedTracker(totalPlannedBytes, req.Transfer.StallSeconds)
	receiptSlices := make([]ReceiptSlice, 0, len(plan.Parts))
	parityReceipts := make([]ReceiptSlice, 0, len(plan.ParityParts))
	fullMD5 := md5.New()
	fullSHA := sha256.New()
	var skipped int
	var completedBytes int64

	persistProgressiveReceipt := func(fileMD5, fileSHA256 string) string {
		return writeUploadReceipt(req.LogDir, UploadReceipt{
			Schema:       4,
			Source:       plan.SourcePath,
			FileName:     plan.FileName,
			BaseName:     plan.BaseName,
			Dest:         dest,
			Mode:         "slice",
			TotalBytes:   plan.TotalBytes,
			SliceSize:    req.Transfer.SliceSize,
			SliceCount:   plan.PartCount,
			ParityShards: plan.ParityShards,
			VerifyMode:   req.Transfer.VerifyMode,
			FileMD5:      fileMD5,
			FileSHA256:   fileSHA256,
			FinishedAt:   time.Now().Format(time.RFC3339),
			Slices:       receiptSlices,
			ParitySlices: parityReceipts,
		})
	}

	// ===== Stage 1: Upload K Data Slices (100% untouched standard byte slices) =====
	for _, part := range plan.Parts {
		if err := ctx.Err(); err != nil {
			return fail("slice", totalPlannedBytes, err)
		}

		remoteFile := dest + "/" + part.Name
		fullHashAlreadyFed := false

		// Resume skip check: size + live mode-appropriate integrity verification.
		if req.Transfer.Resume {
			if remoteSz, ok := existing[part.Name]; ok {
				if remoteSz == part.Length {
					localHP, hErr := hashSectionInto(ctx, file, part.Offset, part.Length, fullMD5, fullSHA)
					if hErr != nil {
						return fail("slice", totalPlannedBytes, fmt.Errorf("计算本地分片 %s 哈希失败: %w", part.Name, hErr))
					}
					fullHashAlreadyFed = true

					canSkip := true
					verifiedSkip := false
					skipReason := "大小一致"
					prior := priorFullVerified[part.Name]
					priorFullMatch := (prior.SHA256 != "" && prior.SHA256 == localHP.SHA256) ||
						(prior.SHA256 == "" && prior.MD5 != "" && prior.MD5 == localHP.MD5)

					switch req.Transfer.VerifyMode {
					case "full":
						remoteMD5, _ := client.RemoteMD5(ctx, remoteFile)
						switch {
						case remoteMD5 != "":
							if remoteMD5 == localHP.MD5 {
								verifiedSkip = true
								skipReason = "大小与远端 MD5 一致"
							} else {
								canSkip = false
								logs.Add("[%d/%d] %s 远端 MD5 不一致（本地 %s / 云端 %s），将重传",
									part.Index, plan.PartCount, part.Name, localHP.MD5, remoteMD5)
							}
						case priorFullMatch:
							// Even with a prior full-verified receipt/manifest, live-check via 4 MiB Range sample
							// (which is 100% full read on slices <= 4 MiB) to catch silent cloud corruption!
							sampled, sErr := VerifyRemoteSliceSample(ctx, client, file, part.Offset, part.Length, remoteFile)
							if sErr == nil {
								verifiedSkip = true
								skipReason = fmt.Sprintf("已校验回执一致 + 实时抽检(%s)通过", config.FormatBytes(sampled))
							} else if errors.Is(sErr, rclone.ErrRangeNotSupported) {
								streamHP, rErr := StreamRemoteHashes(ctx, client, remoteFile)
								if rErr == nil && streamHP.SHA256 == localHP.SHA256 {
									verifiedSkip = true
									skipReason = "大小与回读 SHA-256 一致"
								} else {
									canSkip = false
									logs.Add("[%d/%d] %s 远端不支持 Range 且回读校验未通过，将重传", part.Index, plan.PartCount, part.Name)
								}
							} else {
								canSkip = false
								logs.Add("[%d/%d] %s 实时核验未通过（%v），将重传", part.Index, plan.PartCount, part.Name, sErr)
							}
						default:
							done, pct, _, _, _ := tracker.Sample()
							emit(ProgressSnapshot{
								Mode: "slice", Phase: "verify", Active: true,
								TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
								SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
								SliceBytes: part.Length, SliceDone: part.Length, SlicePercent: 100,
								SkippedSlices: skipped,
								Message:       fmt.Sprintf("正在回读核验已有分片 %d/%d：%s", part.Index, plan.PartCount, part.Name),
							})
							streamHP, sErr := StreamRemoteHashes(ctx, client, remoteFile)
							if sErr == nil && streamHP.SHA256 == localHP.SHA256 {
								verifiedSkip = true
								skipReason = "大小与回读 SHA-256 一致"
							} else {
								canSkip = false
								if sErr != nil {
									logs.Add("[%d/%d] %s 回读核验失败（%v），将重传", part.Index, plan.PartCount, part.Name, sErr)
								} else {
									logs.Add("[%d/%d] %s 回读 SHA-256 不一致，将重传", part.Index, plan.PartCount, part.Name)
								}
							}
						}
					case "sample":
						// Always perform live 4 MiB Range sample check against remote (never skip blindly on JSON)
						if sampled, sErr := VerifyRemoteSliceSample(ctx, client, file, part.Offset, part.Length, remoteFile); sErr == nil {
							verifiedSkip = true
							skipReason = fmt.Sprintf("大小与实时抽检(%s)一致", config.FormatBytes(sampled))
						} else {
							canSkip = false
							logs.Add("[%d/%d] %s 抽检核验未通过（%v），将重传", part.Index, plan.PartCount, part.Name, sErr)
						}
					case "quick":
						// Direct NewObject stat bypasses stale directory list cache
						if liveSz, sErr := client.StatRemote(ctx, remoteFile); sErr == nil && liveSz == part.Length {
							skipReason = "单对象探测大小一致"
						} else {
							canSkip = false
							logs.Add("[%d/%d] %s 单对象探测不一致（%v），将重传", part.Index, plan.PartCount, part.Name, sErr)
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
							MD5:      localHP.MD5,
							SHA256:   localHP.SHA256,
							Verified: verifiedSkip,
							Skipped:  true,
						})
						_ = persistProgressiveReceipt("", "")
						logs.Add("[%d/%d] %s 跳过（%s: %s, sha256=%s…）",
							part.Index, plan.PartCount, part.Name, skipReason, config.FormatBytes(part.Length), shortHash(localHP.SHA256))
						done, pct, spd, eta, stalled := tracker.Sample()
						emit(ProgressSnapshot{
							Mode: "slice", Phase: "slice", Active: true,
							TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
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

		// Emit initial 0% slice status before starting rcat
		{
			done, pct, spd, eta, stalled := tracker.Sample()
			emit(ProgressSnapshot{
				Mode: "slice", Phase: "slice", Active: true,
				TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
				SpeedBps: spd, EtaSec: eta, Stalled: stalled,
				SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
				SliceBytes: part.Length, SliceDone: 0, SlicePercent: 0,
				SkippedSlices: skipped,
				Message:       fmt.Sprintf("正在上传分片 %d/%d：%s", part.Index, plan.PartCount, part.Name),
			})
		}

		var sinkMD5, sinkSHA hash.Hash
		if !fullHashAlreadyFed {
			sinkMD5, sinkSHA = fullMD5, fullSHA
		}

		partStart := time.Now()
		partHP, err := streamUploadPart(ctx, client, file, part, remoteFile, modTime, tracker, sinkMD5, sinkSHA, func(partDone int64) {
			done, pct, spd, eta, stalled := tracker.Sample()
			sp := 0.0
			if part.Length > 0 {
				sp = float64(partDone) / float64(part.Length) * 100.0
			}
			emit(ProgressSnapshot{
				Mode: "slice", Phase: "slice", Active: true,
				TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
				SpeedBps: spd, EtaSec: eta, Stalled: stalled,
				SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
				SliceBytes: part.Length, SliceDone: partDone, SlicePercent: sp,
				SkippedSlices: skipped,
				Message:       fmt.Sprintf("正在上传分片 %d/%d：%s", part.Index, plan.PartCount, part.Name),
			})
		})
		if err != nil {
			return fail("slice", totalPlannedBytes, fmt.Errorf("分片 %s 上传失败（本地源文件未改动，重跑可续传）: %w", part.Name, err))
		}

		// Per-slice verification (full | sample | quick | none)
		verified, vErr := verifyUploadedObject(ctx, client, req.Transfer.VerifyMode, file, part.Offset, part.Length, remoteFile, partHP,
			func(msg string) {
				done, pct, _, _, _ := tracker.Sample()
				emit(ProgressSnapshot{
					Mode: "slice", Phase: "verify", Active: true,
					TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
					SliceIndex: part.Index, SliceTotal: plan.PartCount, SliceName: part.Name,
					SliceBytes: part.Length, SliceDone: part.Length, SlicePercent: 100,
					SkippedSlices: skipped,
					Message:       fmt.Sprintf("分片 %d/%d %s：%s", part.Index, plan.PartCount, msg, part.Name),
				})
			})
		if vErr != nil {
			return fail("slice", totalPlannedBytes, fmt.Errorf("分片 %s 校验失败（未删本地）: %w", part.Name, vErr))
		}
		logs.Add("[%d/%d] %s 上传完成 (%s, sha256=%s…, %.1fs)",
			part.Index, plan.PartCount, part.Name, verifyStatusTag(req.Transfer.VerifyMode), shortHash(partHP.SHA256), time.Since(partStart).Seconds())

		completedBytes += part.Length
		tracker.SetDoneBytes(completedBytes)
		receiptSlices = append(receiptSlices, ReceiptSlice{
			Index:    part.Index,
			Name:     part.Name,
			Bytes:    part.Length,
			MD5:      partHP.MD5,
			SHA256:   partHP.SHA256,
			Verified: verified,
			Skipped:  false,
		})
		_ = persistProgressiveReceipt("", "")
	}

	// Whole-file hashes are now finalized right after Stage 1 (zero extra disk reads).
	fileMD5 := hex.EncodeToString(fullMD5.Sum(nil))
	fileSHA256 := hex.EncodeToString(fullSHA.Sum(nil))

	// Because RS parity is a deterministic function of (source file, K, P, shardSize),
	// if a prior receipt or manifest has the EXACT same whole-file SHA-256 and ParityShards,
	// we already know each parity shard's exact local MD5/SHA-256 without re-reading the entire source file!
	knownParityHP := map[string]HashPair{}
	if localPrev != nil && localPrev.FileSHA256 == fileSHA256 && localPrev.ParityShards == plan.ParityShards {
		for _, ps := range localPrev.ParitySlices {
			if ps.MD5 != "" && ps.SHA256 != "" {
				knownParityHP[ps.Name] = HashPair{MD5: ps.MD5, SHA256: ps.SHA256}
			}
		}
	}
	if rmPrev != nil && rmPrev.FileSHA256 == fileSHA256 && rmPrev.ParityShards == plan.ParityShards {
		for _, ps := range rmPrev.ParitySlices {
			if _, ok := knownParityHP[ps.Name]; !ok && ps.MD5 != "" && ps.SHA256 != "" {
				knownParityHP[ps.Name] = HashPair{MD5: ps.MD5, SHA256: ps.SHA256}
			}
		}
	}

	// ===== Stage 2: Optional Systematic Reed-Solomon Parity Shards (zero temp disk) =====
	for pIdx, pPart := range plan.ParityParts {
		if err := ctx.Err(); err != nil {
			return fail("slice", totalPlannedBytes, err)
		}
		remoteParity := dest + "/" + pPart.Name
		parityAt, err := newParityShardReaderAt(file, plan, pIdx)
		if err != nil {
			return fail("slice", totalPlannedBytes, err)
		}

		// Check resume skip for parity shard without unnecessary full-file RS recomputation
		if req.Transfer.Resume {
			if remoteSz, ok := existingParity[pPart.Name]; ok && remoteSz == pPart.Length {
				localPHP, hasKnown := knownParityHP[pPart.Name]
				ensureLocalPHP := func() error {
					if hasKnown {
						return nil
					}
					hp, hErr := computeReaderHashes(ctx, io.NewSectionReader(parityAt, 0, pPart.Length))
					if hErr != nil {
						return hErr
					}
					localPHP = hp
					hasKnown = true
					return nil
				}

				canSkip := true
				verifiedSkip := false
				skipReason := "大小一致"

				switch req.Transfer.VerifyMode {
				case "full":
					if err := ensureLocalPHP(); err != nil {
						return fail("slice", totalPlannedBytes, fmt.Errorf("计算纠删片 %s 哈希失败: %w", pPart.Name, err))
					}
					prior := priorFullVerified[pPart.Name]
					priorFullMatch := (prior.SHA256 != "" && prior.SHA256 == localPHP.SHA256) ||
						(prior.SHA256 == "" && prior.MD5 != "" && prior.MD5 == localPHP.MD5)

					if rMD5, _ := client.RemoteMD5(ctx, remoteParity); rMD5 != "" {
						if rMD5 == localPHP.MD5 {
							verifiedSkip = true
							skipReason = "远端 MD5 一致"
						} else {
							canSkip = false
							logs.Add("[RS %d/%d] %s 远端 MD5 不一致，将重传", pPart.Index, plan.ParityShards, pPart.Name)
						}
					} else if priorFullMatch {
						if sampled, sErr := VerifyRemoteSliceSample(ctx, client, parityAt, 0, pPart.Length, remoteParity); sErr == nil {
							verifiedSkip = true
							skipReason = fmt.Sprintf("已校验回执一致 + 实时抽检(%s)通过", config.FormatBytes(sampled))
						} else if errors.Is(sErr, rclone.ErrRangeNotSupported) {
							if sHP, rErr := StreamRemoteHashes(ctx, client, remoteParity); rErr == nil && sHP.SHA256 == localPHP.SHA256 {
								verifiedSkip = true
								skipReason = "回读 SHA-256 一致"
							} else {
								canSkip = false
								logs.Add("[RS %d/%d] %s 回读校验未通过，将重传", pPart.Index, plan.ParityShards, pPart.Name)
							}
						} else {
							canSkip = false
							logs.Add("[RS %d/%d] %s 实时抽检未通过（%v），将重传", pPart.Index, plan.ParityShards, pPart.Name, sErr)
						}
					} else if sHP, sErr := StreamRemoteHashes(ctx, client, remoteParity); sErr == nil && sHP.SHA256 == localPHP.SHA256 {
						verifiedSkip = true
						skipReason = "回读 SHA-256 一致"
					} else {
						canSkip = false
						if sErr != nil {
							logs.Add("[RS %d/%d] %s 回读核验失败（%v），将重传", pPart.Index, plan.ParityShards, pPart.Name, sErr)
						} else {
							logs.Add("[RS %d/%d] %s 回读 SHA-256 不一致，将重传", pPart.Index, plan.ParityShards, pPart.Name)
						}
					}
				case "sample":
					if sampled, sErr := VerifyRemoteSliceSample(ctx, client, parityAt, 0, pPart.Length, remoteParity); sErr == nil {
						verifiedSkip = true
						skipReason = fmt.Sprintf("实时抽检(%s)通过", config.FormatBytes(sampled))
					} else {
						canSkip = false
						logs.Add("[RS %d/%d] %s 抽检核验未通过（%v），将重传", pPart.Index, plan.ParityShards, pPart.Name, sErr)
					}
				case "quick":
					if liveSz, sErr := client.StatRemote(ctx, remoteParity); sErr == nil && liveSz == pPart.Length {
						skipReason = "单对象探测大小一致"
					} else {
						canSkip = false
						logs.Add("[RS %d/%d] %s 单对象探测不一致（%v），将重传", pPart.Index, plan.ParityShards, pPart.Name, sErr)
					}
				}

				if canSkip {
					// Populate parity shard digest for the remote manifest (instant if knownParityHP matched fileSHA256)
					if err := ensureLocalPHP(); err != nil {
						return fail("slice", totalPlannedBytes, fmt.Errorf("计算纠删片 %s 哈希失败: %w", pPart.Name, err))
					}
					skipped++
					completedBytes += pPart.Length
					tracker.SetDoneBytes(completedBytes)
					parityReceipts = append(parityReceipts, ReceiptSlice{
						Index:    pPart.Index,
						Name:     pPart.Name,
						Bytes:    pPart.Length,
						MD5:      localPHP.MD5,
						SHA256:   localPHP.SHA256,
						Verified: verifiedSkip,
						Skipped:  true,
					})
					_ = persistProgressiveReceipt(fileMD5, fileSHA256)
					logs.Add("[RS %d/%d] %s 跳过（%s, sha256=%s…）",
						pPart.Index, plan.ParityShards, pPart.Name, skipReason, shortHash(localPHP.SHA256))
					done, pct, spd, eta, stalled := tracker.Sample()
					emit(ProgressSnapshot{
						Mode: "slice", Phase: "parity", Active: true,
						TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
						SpeedBps: spd, EtaSec: eta, Stalled: stalled,
						SliceIndex: pPart.Index, SliceTotal: plan.ParityShards, SliceName: pPart.Name,
						SliceBytes: pPart.Length, SliceDone: pPart.Length, SlicePercent: 100,
						SkippedSlices: skipped,
						Message:       fmt.Sprintf("纠删片 %d/%d 已存在（%s），跳过", pPart.Index, plan.ParityShards, skipReason),
					})
					continue
				}
			}
		}

		{
			done, pct, spd, eta, stalled := tracker.Sample()
			emit(ProgressSnapshot{
				Mode: "slice", Phase: "parity", Active: true,
				TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
				SpeedBps: spd, EtaSec: eta, Stalled: stalled,
				SliceIndex: pPart.Index, SliceTotal: plan.ParityShards, SliceName: pPart.Name,
				SliceBytes: pPart.Length, SliceDone: 0, SlicePercent: 0,
				SkippedSlices: skipped,
				Message:       fmt.Sprintf("正在流式生成并上传纠删片 %d/%d：%s", pPart.Index, plan.ParityShards, pPart.Name),
			})
		}

		pStart := time.Now()
		pHP, err := streamUploadParityShard(ctx, client, parityAt, pPart, remoteParity, modTime, tracker, func(partDone int64) {
			done, pct, spd, eta, stalled := tracker.Sample()
			sp := 0.0
			if pPart.Length > 0 {
				sp = float64(partDone) / float64(pPart.Length) * 100.0
			}
			emit(ProgressSnapshot{
				Mode: "slice", Phase: "parity", Active: true,
				TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
				SpeedBps: spd, EtaSec: eta, Stalled: stalled,
				SliceIndex: pPart.Index, SliceTotal: plan.ParityShards, SliceName: pPart.Name,
				SliceBytes: pPart.Length, SliceDone: partDone, SlicePercent: sp,
				SkippedSlices: skipped,
				Message:       fmt.Sprintf("正在流式生成并上传纠删片 %d/%d：%s", pPart.Index, plan.ParityShards, pPart.Name),
			})
		})
		if err != nil {
			return fail("slice", totalPlannedBytes, fmt.Errorf("纠删片 %s 上传失败: %w", pPart.Name, err))
		}

		verified, vErr := verifyUploadedObject(ctx, client, req.Transfer.VerifyMode, parityAt, 0, pPart.Length, remoteParity, pHP,
			func(msg string) {
				done, pct, _, _, _ := tracker.Sample()
				emit(ProgressSnapshot{
					Mode: "slice", Phase: "verify", Active: true,
					TotalBytes: totalPlannedBytes, DoneBytes: done, Percent: pct,
					SliceIndex: pPart.Index, SliceTotal: plan.ParityShards, SliceName: pPart.Name,
					SliceBytes: pPart.Length, SliceDone: pPart.Length, SlicePercent: 100,
					SkippedSlices: skipped,
					Message:       fmt.Sprintf("纠删片 %d/%d %s：%s", pPart.Index, plan.ParityShards, msg, pPart.Name),
				})
			})
		if vErr != nil {
			return fail("slice", totalPlannedBytes, fmt.Errorf("纠删片 %s 校验失败（未删本地）: %w", pPart.Name, vErr))
		}
		logs.Add("[RS %d/%d] %s 上传完成 (%s, sha256=%s…, %.1fs)",
			pPart.Index, plan.ParityShards, pPart.Name, verifyStatusTag(req.Transfer.VerifyMode), shortHash(pHP.SHA256), time.Since(pStart).Seconds())

		completedBytes += pPart.Length
		tracker.SetDoneBytes(completedBytes)
		parityReceipts = append(parityReceipts, ReceiptSlice{
			Index:    pPart.Index,
			Name:     pPart.Name,
			Bytes:    pPart.Length,
			MD5:      pHP.MD5,
			SHA256:   pHP.SHA256,
			Verified: verified,
			Skipped:  false,
		})
		_ = persistProgressiveReceipt(fileMD5, fileSHA256)
	}

	// ===== Stage 3: Write tiny (~2 KB) remote plain-JSON manifest (.relay.json) =====
	if plan.TotalBytes > 0 {
		rmManifest := RemoteManifest{
			Schema:       4,
			FileName:     plan.FileName,
			BaseName:     plan.BaseName,
			Ext:          plan.Ext,
			TotalBytes:   plan.TotalBytes,
			ShardSize:    plan.Parts[0].Length,
			DataShards:   plan.PartCount,
			ParityShards: plan.ParityShards,
			VerifyMode:   req.Transfer.VerifyMode,
			FileMD5:      fileMD5,
			FileSHA256:   fileSHA256,
			CreatedAt:    time.Now().Format(time.RFC3339),
			DataSlices:   make([]ManifestShard, 0, len(receiptSlices)),
			ParitySlices: make([]ManifestShard, 0, len(parityReceipts)),
		}
		for _, s := range receiptSlices {
			rmManifest.DataSlices = append(rmManifest.DataSlices, ManifestShard{
				Index: s.Index, Name: s.Name, Bytes: s.Bytes, MD5: s.MD5, SHA256: s.SHA256, Verified: s.Verified,
			})
		}
		for _, s := range parityReceipts {
			rmManifest.ParitySlices = append(rmManifest.ParitySlices, ManifestShard{
				Index: s.Index, Name: s.Name, Bytes: s.Bytes, MD5: s.MD5, SHA256: s.SHA256, Verified: s.Verified,
			})
		}
		if mErr := saveRemoteManifest(ctx, client, dest, rmManifest); mErr != nil {
			if plan.ParityShards > 0 {
				return fail("slice", totalPlannedBytes, fmt.Errorf("写入远端纠删校验清单 %s 失败: %w", manifestFileName(plan.FileName), mErr))
			}
			logs.Add("提示：写入远端校验清单 %s 失败（不影响数据片独立还原）: %v", manifestFileName(plan.FileName), mErr)
		} else {
			logs.Add("远端校验清单已写入: %s", manifestFileName(plan.FileName))
		}
	}

	receiptPath := persistProgressiveReceipt(fileMD5, fileSHA256)
	if receiptPath != "" {
		logs.Add("本地上传回执已写入: %s (MD5: %s | SHA-256: %s)", receiptPath, fileMD5, fileSHA256)
	}

	totalShardsDone := plan.PartCount + plan.ParityShards
	deleted := false
	if req.Transfer.DeleteLocal {
		emit(ProgressSnapshot{
			Mode: "slice", Phase: "delete", Active: true,
			TotalBytes: totalPlannedBytes, DoneBytes: totalPlannedBytes, Percent: 100,
			SliceIndex: totalShardsDone, SliceTotal: totalShardsDone, SkippedSlices: skipped,
			MD5: fileMD5, SHA256: fileSHA256,
			Message: "所有分片校验通过，正在经安全闸门删除本地源文件…",
		})
		if err := RemoveLocalGated(plan.SourcePath, req.ProtectedDirs...); err != nil {
			return fail("slice", totalPlannedBytes, err)
		}
		deleted = true
		logs.Add("已通过安全闸门删除本地源文件: %s", plan.SourcePath)
	}

	parityNote := ""
	if plan.ParityShards > 0 {
		parityNote = fmt.Sprintf(" + %d RS 纠删片", plan.ParityShards)
	}
	logs.Add("分卷上传全部完成：共 %d 片%s（跳过 %d 片），SHA-256: %s，耗时 %s",
		plan.PartCount, parityNote, skipped, fileSHA256, time.Since(startedAt).Round(time.Millisecond))
	emit(ProgressSnapshot{
		Mode: "slice", Phase: "done", Active: false,
		TotalBytes: totalPlannedBytes, DoneBytes: totalPlannedBytes, Percent: 100,
		SliceIndex: totalShardsDone, SliceTotal: totalShardsDone, SlicePercent: 100,
		SkippedSlices: skipped, MD5: fileMD5, SHA256: fileSHA256, ReceiptPath: receiptPath,
		Message: fmt.Sprintf("分卷上传完成（%d 片%s，跳过 %d，SHA-256: %s…）", plan.PartCount, parityNote, skipped, shortHash(fileSHA256)),
	})
	return UploadResult{
		Mode:         "slice",
		TotalBytes:   plan.TotalBytes,
		PartCount:    plan.PartCount,
		ParityCount:  plan.ParityShards,
		SkippedParts: skipped,
		MD5:          fileMD5,
		SHA256:       fileSHA256,
		ReceiptPath:  receiptPath,
		DeletedLocal: deleted,
		Elapsed:      time.Since(startedAt),
	}, nil
}

func verifyUploadedObject(
	ctx context.Context,
	client *rclone.Client,
	verifyMode string,
	localAt io.ReaderAt,
	offset, length int64,
	remoteFile string,
	localHP HashPair,
	onStatus func(msg string),
) (bool, error) {
	switch verifyMode {
	case "full":
		if onStatus != nil {
			onStatus("正在完整校验")
		}
		if rMD5, err := client.RemoteMD5(ctx, remoteFile); err == nil && rMD5 != "" {
			if rMD5 != localHP.MD5 {
				return false, fmt.Errorf("远端 MD5 校验不通过（本地 %s / 云端 %s）", localHP.MD5, rMD5)
			}
			return true, nil
		}
		streamHP, err := StreamRemoteHashes(ctx, client, remoteFile)
		if err != nil {
			return false, err
		}
		if streamHP.SHA256 != localHP.SHA256 {
			return false, fmt.Errorf("回读 SHA-256 校验不通过（本地 %s / 云端 %s）", localHP.SHA256, streamHP.SHA256)
		}
		return true, nil
	case "sample":
		if onStatus != nil {
			onStatus("正在抽检回读")
		}
		if _, err := VerifyRemoteSliceSample(ctx, client, localAt, offset, length, remoteFile); err != nil {
			return false, err
		}
		return true, nil
	case "quick":
		// Direct NewObject stat bypasses OpenList directory listing cache!
		remoteSz, err := client.StatRemote(ctx, remoteFile)
		if err != nil {
			return false, fmt.Errorf("快速校验探测对象失败: %w", err)
		}
		if remoteSz != length {
			return false, fmt.Errorf("快速校验大小不符（本地 %d / 云端 %d）", length, remoteSz)
		}
		return false, nil
	default:
		return false, nil
	}
}

func verifyStatusTag(mode string) string {
	switch mode {
	case "full":
		return "完整校验通过"
	case "sample":
		return "Range 抽检通过"
	case "quick":
		return "快速探测通过"
	default:
		return "未校验"
	}
}

type sectionHashReader struct {
	sec     *io.SectionReader
	hMD5    hash.Hash
	hSHA    hash.Hash
	fullMD5 hash.Hash
	fullSHA hash.Hash
	done    *atomic.Int64
	tracker *SpeedTracker
}

func (r *sectionHashReader) Read(p []byte) (int, error) {
	n, err := r.sec.Read(p)
	if n > 0 {
		if r.hMD5 != nil {
			_, _ = r.hMD5.Write(p[:n])
		}
		if r.hSHA != nil {
			_, _ = r.hSHA.Write(p[:n])
		}
		if r.fullMD5 != nil {
			_, _ = r.fullMD5.Write(p[:n])
		}
		if r.fullSHA != nil {
			_, _ = r.fullSHA.Write(p[:n])
		}
		r.done.Add(int64(n))
		r.tracker.AddBytes(int64(n))
	}
	return n, err
}

func hashSectionInto(ctx context.Context, file *os.File, offset, length int64, fullMD5, fullSHA hash.Hash) (HashPair, error) {
	sec := io.NewSectionReader(file, offset, length)
	partMD5 := md5.New()
	partSHA := sha256.New()
	buf := make([]byte, 1024*1024)
	for {
		if err := ctx.Err(); err != nil {
			return HashPair{}, err
		}
		n, err := sec.Read(buf)
		if n > 0 {
			_, _ = partMD5.Write(buf[:n])
			_, _ = partSHA.Write(buf[:n])
			if fullMD5 != nil {
				_, _ = fullMD5.Write(buf[:n])
			}
			if fullSHA != nil {
				_, _ = fullSHA.Write(buf[:n])
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return HashPair{}, err
		}
	}
	return HashPair{
		MD5:    hex.EncodeToString(partMD5.Sum(nil)),
		SHA256: hex.EncodeToString(partSHA.Sum(nil)),
	}, nil
}

func computeLocalFileHashes(ctx context.Context, path string) (HashPair, error) {
	f, err := os.Open(path)
	if err != nil {
		return HashPair{}, err
	}
	defer f.Close()
	return computeReaderHashes(ctx, f)
}

// streamUploadPart reads [part.Offset, part.Offset+part.Length) via SectionReader (impossible to mis-seek),
// computes MD5 + SHA-256 on the fly (plus optional running whole-file hashes with retry-safe state checkpointing),
// and streams directly into embedded rclone RcatSize with zero temp disk and zero subprocess.
func streamUploadPart(
	ctx context.Context,
	client *rclone.Client,
	file *os.File,
	part SlicePart,
	remoteFile string,
	modTime time.Time,
	tracker *SpeedTracker,
	fullMD5 hash.Hash,
	fullSHA hash.Hash,
	onTick func(partDone int64),
) (HashPair, error) {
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

	var md5Snap, shaSnap []byte
	if fullMD5 != nil {
		if bm, ok := fullMD5.(encoding.BinaryMarshaler); ok {
			md5Snap, _ = bm.MarshalBinary()
		}
	}
	if fullSHA != nil {
		if bm, ok := fullSHA.(encoding.BinaryMarshaler); ok {
			shaSnap, _ = bm.MarshalBinary()
		}
	}

	attempts := maxInt(1, client.Retries)
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if ctx.Err() != nil {
			return HashPair{}, ctx.Err()
		}
		prev := partDone.Swap(0)
		if prev > 0 {
			tracker.SubBytes(prev)
		}
		if fullMD5 != nil && len(md5Snap) > 0 {
			if bu, ok := fullMD5.(encoding.BinaryUnmarshaler); ok {
				_ = bu.UnmarshalBinary(md5Snap)
			}
		}
		if fullSHA != nil && len(shaSnap) > 0 {
			if bu, ok := fullSHA.(encoding.BinaryUnmarshaler); ok {
				_ = bu.UnmarshalBinary(shaSnap)
			}
		}
		hMD5 := md5.New()
		hSHA := sha256.New()
		reader := &sectionHashReader{
			sec:     io.NewSectionReader(file, part.Offset, part.Length),
			hMD5:    hMD5,
			hSHA:    hSHA,
			fullMD5: fullMD5,
			fullSHA: fullSHA,
			done:    &partDone,
			tracker: tracker,
		}
		err := client.RcatStream(ctx, remoteFile, reader, part.Length, modTime)
		if err == nil {
			if partDone.Load() != part.Length {
				lastErr = fmt.Errorf("实际发送字节数不符（期望 %d / 实发 %d）", part.Length, partDone.Load())
			} else {
				return HashPair{
					MD5:    hex.EncodeToString(hMD5.Sum(nil)),
					SHA256: hex.EncodeToString(hSHA.Sum(nil)),
				}, nil
			}
		} else {
			lastErr = err
		}
		if ctx.Err() != nil {
			return HashPair{}, ctx.Err()
		}
		if attempt+1 < attempts {
			wait := time.Duration(minInt(10, attempt+1)) * time.Second
			select {
			case <-ctx.Done():
				return HashPair{}, ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	return HashPair{}, fmt.Errorf("流式分片上传失败: %w", lastErr)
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

	// Verification (full | sample | quick | none)
	if req.Transfer.VerifyMode != "none" {
		emit(ProgressSnapshot{
			Mode: "direct", Phase: "verify", Active: true,
			TotalBytes: plan.TotalBytes, DoneBytes: plan.TotalBytes, Percent: 100,
			Message: fmt.Sprintf("正在校验 (%s)：%s", req.Transfer.VerifyMode, plan.FileName),
		})
		if req.Transfer.VerifyMode == "sample" {
			sampled, sErr := VerifyRemoteFileSample(ctx, client, plan.SourcePath, dest+"/"+plan.FileName)
			if sErr != nil {
				return fail("direct", plan.TotalBytes, fmt.Errorf("抽检校验不通过（未删除本地文件）: %w", sErr))
			}
			logs.Add("Range 抽检通过（回读 %s）: %s", config.FormatBytes(sampled), plan.FileName)
		} else {
			if vErr := client.VerifyFile(ctx, plan.SourcePath, dest, req.Transfer.VerifyMode); vErr != nil {
				return fail("direct", plan.TotalBytes, fmt.Errorf("校验不通过（未删除本地文件）: %w", vErr))
			}
			logs.Add("校验通过 (%s): %s", req.Transfer.VerifyMode, plan.FileName)
		}
	}

	// Compute whole-file MD5 + SHA-256 for the local receipt before any gated deletion.
	hp, hErr := computeLocalFileHashes(ctx, plan.SourcePath)
	if hErr != nil {
		return fail("direct", plan.TotalBytes, fmt.Errorf("计算本地源文件完整哈希失败（未删除本地文件）: %w", hErr))
	}
	receiptPath := writeUploadReceipt(req.LogDir, UploadReceipt{
		Schema:     4,
		Source:     plan.SourcePath,
		FileName:   plan.FileName,
		BaseName:   plan.BaseName,
		Dest:       dest,
		Mode:       "direct",
		TotalBytes: plan.TotalBytes,
		SliceCount: 1,
		VerifyMode: req.Transfer.VerifyMode,
		FileMD5:    hp.MD5,
		FileSHA256: hp.SHA256,
		FinishedAt: time.Now().Format(time.RFC3339),
	})
	if receiptPath != "" {
		logs.Add("本地上传回执已写入: %s (MD5: %s | SHA-256: %s)", receiptPath, hp.MD5, hp.SHA256)
	}

	deleted := false
	if req.Transfer.DeleteLocal {
		emit(ProgressSnapshot{
			Mode: "direct", Phase: "delete", Active: true,
			TotalBytes: plan.TotalBytes, DoneBytes: plan.TotalBytes, Percent: 100,
			MD5: hp.MD5, SHA256: hp.SHA256,
			Message: "校验通过，正在经安全闸门删除本地源文件…",
		})
		if err := RemoveLocalGated(plan.SourcePath, req.ProtectedDirs...); err != nil {
			return fail("direct", plan.TotalBytes, err)
		}
		deleted = true
		logs.Add("已通过安全闸门删除本地源文件: %s", plan.SourcePath)
	}

	logs.Add("直传任务全部完成，SHA-256: %s，耗时 %s", hp.SHA256, time.Since(startedAt).Round(time.Millisecond))
	emit(ProgressSnapshot{
		Mode: "direct", Phase: "done", Active: false,
		TotalBytes: plan.TotalBytes, DoneBytes: plan.TotalBytes, Percent: 100,
		MD5: hp.MD5, SHA256: hp.SHA256,
		ReceiptPath: receiptPath,
		Message:     fmt.Sprintf("上传完成（SHA-256: %s…）", shortHash(hp.SHA256)),
	})
	return UploadResult{
		Mode:         "direct",
		TotalBytes:   plan.TotalBytes,
		PartCount:    1,
		MD5:          hp.MD5,
		SHA256:       hp.SHA256,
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

func loadLocalReceipt(logDir string, plan SlicePlan, dest string) *UploadReceipt {
	if strings.TrimSpace(logDir) == "" {
		return nil
	}
	raw, err := os.ReadFile(receiptFilePath(logDir, plan.FileName))
	if err != nil {
		return nil
	}
	var prev UploadReceipt
	if err := json.Unmarshal(raw, &prev); err != nil {
		return nil
	}
	if prev.Dest != dest || prev.TotalBytes != plan.TotalBytes || prev.SliceCount != plan.PartCount {
		return nil
	}
	return &prev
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

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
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
