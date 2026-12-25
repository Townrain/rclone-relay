package engine

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"rclone-relay/internal/config"
)

// SlicePart describes one contiguous byte slice of a source file (or a Reed-Solomon parity shard).
type SlicePart struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`
}

// SlicePlan is the deterministic, pure-function plan for direct vs sliced upload (with optional RS parity).
type SlicePlan struct {
	SourcePath     string      `json:"source_path"`
	FileName       string      `json:"file_name"`
	BaseName       string      `json:"base_name"`
	Ext            string      `json:"ext"`
	TotalBytes     int64       `json:"total_bytes"`
	UseSlice       bool        `json:"use_slice"`
	SliceMode      string      `json:"slice_mode"`
	SliceThreshold int64       `json:"slice_threshold"`
	SliceSize      int64       `json:"slice_size"`
	HardMaxSlice   int64       `json:"hard_max_slice"`
	PartCount      int         `json:"part_count"`
	ParityShards   int         `json:"parity_shards,omitempty"`
	Reason         string      `json:"reason"`
	Parts          []SlicePart `json:"parts,omitempty"`
	ParityParts    []SlicePart `json:"parity_parts,omitempty"`
}

// BuildSlicePlan dynamically decides direct vs sliced transfer and generates exact slice offsets
// plus optional systematic Reed-Solomon parity shard metadata.
// All thresholds and sizes come strictly from cfg — nothing is hardcoded.
func BuildSlicePlan(sourcePath string, totalBytes int64, cfg config.TransferConfig) (SlicePlan, error) {
	if totalBytes < 0 {
		return SlicePlan{}, errors.New("文件大小不能为负")
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.SliceMode))
	if mode == "" {
		mode = "auto"
	}

	threshold, err := config.ParseByteSize(cfg.SliceThreshold)
	if err != nil {
		return SlicePlan{}, fmt.Errorf("分片阈值无效: %w", err)
	}
	sliceSize, err := config.ParseByteSize(cfg.SliceSize)
	if err != nil {
		return SlicePlan{}, fmt.Errorf("分片大小无效: %w", err)
	}
	hardMax, err := config.ParseByteSize(cfg.HardMaxSlice)
	if err != nil {
		return SlicePlan{}, fmt.Errorf("分片硬上限无效: %w", err)
	}
	if cfg.ParityShards < 0 || cfg.ParityShards > 32 {
		return SlicePlan{}, fmt.Errorf("纠删冗余片数应在 0..32 之间，当前为 %d", cfg.ParityShards)
	}

	fileName := filepath.Base(sourcePath)
	ext := filepath.Ext(fileName)
	baseName := strings.TrimSuffix(fileName, ext)

	plan := SlicePlan{
		SourcePath:     sourcePath,
		FileName:       fileName,
		BaseName:       baseName,
		Ext:            ext,
		TotalBytes:     totalBytes,
		SliceMode:      mode,
		SliceThreshold: threshold,
		SliceSize:      sliceSize,
		HardMaxSlice:   hardMax,
	}

	switch mode {
	case "never":
		plan.UseSlice = false
		plan.PartCount = 1
		plan.Reason = "已设定为仅直传模式（不分片）"
		if cfg.ParityShards > 0 {
			plan.Reason += "；提示：直传模式不生成纠删冗余片，如需纠删保护请启用分片"
		}
		return plan, nil
	case "always":
		plan.UseSlice = true
		plan.Reason = fmt.Sprintf("已设定强制分片，每片 %s", config.FormatBytes(sliceSize))
	case "auto":
		if threshold > 0 && totalBytes > threshold {
			plan.UseSlice = true
			plan.Reason = fmt.Sprintf("文件大小 %s 超过分片阈值 %s，自动按 %s 流式分片",
				config.FormatBytes(totalBytes), config.FormatBytes(threshold), config.FormatBytes(sliceSize))
		} else {
			plan.UseSlice = false
			plan.PartCount = 1
			if threshold > 0 {
				plan.Reason = fmt.Sprintf("文件大小 %s 未超过阈值 %s，走普通直传",
					config.FormatBytes(totalBytes), config.FormatBytes(threshold))
			} else {
				plan.Reason = "自动分片阈值为 0（关闭），走普通直传"
			}
			if cfg.ParityShards > 0 {
				plan.Reason += "；提示：未触发分片时不生成纠删冗余片（改用强制分片或调小阈值可生效）"
			}
			return plan, nil
		}
	default:
		return SlicePlan{}, fmt.Errorf("不支持的分片模式: %q", mode)
	}

	if sliceSize <= 0 {
		return SlicePlan{}, errors.New("启用分片时，分片大小必须大于 0")
	}
	if hardMax > 0 && sliceSize > hardMax {
		return SlicePlan{}, fmt.Errorf("分片大小 %s 超过上限 %s，请调小分片大小",
			config.FormatBytes(sliceSize), config.FormatBytes(hardMax))
	}

	n := 1
	if totalBytes > 0 {
		n = int(math.Ceil(float64(totalBytes) / float64(sliceSize)))
	}
	width := 3
	if n >= 1000 {
		width = len(fmt.Sprintf("%d", n))
	}
	parts := make([]SlicePart, 0, n)
	var offset int64
	for i := 1; i <= n; i++ {
		length := sliceSize
		if totalBytes-offset < length {
			length = totalBytes - offset
		}
		if totalBytes == 0 {
			length = 0
		}
		partTag := fmt.Sprintf("part%0*dof%0*d", width, i, width, n)
		parts = append(parts, SlicePart{
			Index:  i,
			Name:   fmt.Sprintf("%s.%s%s", baseName, partTag, ext),
			Offset: offset,
			Length: length,
		})
		offset += length
	}
	plan.PartCount = len(parts)
	plan.Parts = parts

	if cfg.ParityShards > 0 && totalBytes > 0 {
		if n+cfg.ParityShards > 256 {
			return SlicePlan{}, fmt.Errorf("启用纠删冗余时，数据片(%d) + 校验片(%d) 不能超过 256，请调大分片大小或减少冗余片数", n, cfg.ParityShards)
		}
		// Parity shard size equals the actual max data shard length (equals sliceSize when n > 1, or totalBytes when n == 1).
		parityLen := parts[0].Length
		pWidth := 3
		parityParts := make([]SlicePart, 0, cfg.ParityShards)
		for p := 1; p <= cfg.ParityShards; p++ {
			parityParts = append(parityParts, SlicePart{
				Index:  p,
				Name:   fmt.Sprintf("%s.parity%0*dof%0*d.rs", fileName, pWidth, p, pWidth, cfg.ParityShards),
				Offset: 0,
				Length: parityLen,
			})
		}
		plan.ParityShards = cfg.ParityShards
		plan.ParityParts = parityParts
		plan.Reason += fmt.Sprintf("（含 %d 个 RS 纠删冗余片，可容忍任意 %d 片丢失或损坏）", cfg.ParityShards, cfg.ParityShards)
	}
	return plan, nil
}
