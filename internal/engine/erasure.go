package engine

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/klauspost/reedsolomon"

	"rclone-relay/internal/rclone"
)

const (
	rsStripeSize    = 256 * 1024 // 256 KiB stripe -> < 1 MiB RAM for encoding even 125+ data slices
	manifestMaxSize = 4 * 1024 * 1024
)

// parityFileRe matches systematic RS parity slices: <FileName>.parity001of002.rs
var parityFileRe = regexp.MustCompile(`^(.+?)\.parity(\d+)of(\d+)\.rs$`)

// RemoteManifest is a tiny (~1-3 KB) plain JSON sidecar uploaded alongside sliced archives
// as <FileName>.relay.json. Data slices remain 100% untouched standard byte slices so
// original rclone + cat/copy /b always works with zero format lock-in.
type RemoteManifest struct {
	Schema       int             `json:"schema"`
	FileName     string          `json:"file_name"`
	BaseName     string          `json:"base_name"`
	Ext          string          `json:"ext"`
	TotalBytes   int64           `json:"total_bytes"`
	ShardSize    int64           `json:"shard_size"`
	DataShards   int             `json:"data_shards"`
	ParityShards int             `json:"parity_shards"`
	FileMD5      string          `json:"file_md5,omitempty"`
	FileSHA256   string          `json:"file_sha256,omitempty"`
	CreatedAt    string          `json:"created_at"`
	DataSlices   []ManifestShard `json:"data_slices"`
	ParitySlices []ManifestShard `json:"parity_slices,omitempty"`
}

type ManifestShard struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	MD5    string `json:"md5,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

func manifestFileName(fileName string) string {
	return fileName + ".relay.json"
}

func loadRemoteManifest(ctx context.Context, client *rclone.Client, remoteDir, fileName string) (*RemoteManifest, error) {
	remotePath := strings.TrimRight(remoteDir, "/") + "/" + manifestFileName(fileName)
	raw, err := client.ReadRemoteBytes(ctx, remotePath, manifestMaxSize)
	if err != nil {
		return nil, err
	}
	var m RemoteManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("解析远端校验清单失败 (%s): %w", manifestFileName(fileName), err)
	}
	if m.DataShards <= 0 || m.ShardSize <= 0 || len(m.DataSlices) != m.DataShards {
		return nil, fmt.Errorf("远端校验清单字段不完整 (%s)", manifestFileName(fileName))
	}
	return &m, nil
}

func saveRemoteManifest(ctx context.Context, client *rclone.Client, remoteDir string, m RemoteManifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	remotePath := strings.TrimRight(remoteDir, "/") + "/" + manifestFileName(m.FileName)
	return client.WriteRemoteBytes(ctx, remotePath, append(data, '\n'))
}

// parityShardReaderAt computes arbitrary byte ranges of a single systematic Reed-Solomon parity shard
// on the fly directly from the local source file using only (P+1)*256KiB RAM and zero temporary disk.
// Implementing io.ReaderAt allows both streaming upload AND instant Range sampling verification!
type parityShardReaderAt struct {
	file      *os.File
	parts     []SlicePart
	enc       reedsolomon.Encoder
	parityCnt int
	parityIdx int   // 0-based parity shard index
	shardSize int64 // logical shard length (parts[0].Length)
}

func newParityShardReaderAt(file *os.File, plan SlicePlan, parityIdx int) (*parityShardReaderAt, error) {
	if plan.PartCount <= 0 || plan.ParityShards <= 0 || parityIdx < 0 || parityIdx >= plan.ParityShards {
		return nil, errors.New("无效的纠删冗余分片参数")
	}
	enc, err := reedsolomon.New(plan.PartCount, plan.ParityShards)
	if err != nil {
		return nil, fmt.Errorf("初始化 Reed-Solomon 编码器失败: %w", err)
	}
	return &parityShardReaderAt{
		file:      file,
		parts:     plan.Parts,
		enc:       enc,
		parityCnt: plan.ParityShards,
		parityIdx: parityIdx,
		shardSize: plan.Parts[0].Length,
	}, nil
}

func (p *parityShardReaderAt) ReadAt(dst []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if off >= p.shardSize {
		return 0, io.EOF
	}
	want := len(dst)
	if int64(want) > p.shardSize-off {
		want = int(p.shardSize - off)
	}

	written := 0
	for written < want {
		chunk := want - written
		if chunk > rsStripeSize {
			chunk = rsStripeSize
		}
		curOff := off + int64(written)

		dataBuf := make([]byte, chunk)
		parity := make([][]byte, p.parityCnt)
		for i := range parity {
			parity[i] = make([]byte, chunk)
		}

		for idx, part := range p.parts {
			for i := range dataBuf {
				dataBuf[i] = 0
			}
			if curOff < part.Length {
				avail := part.Length - curOff
				if avail > int64(chunk) {
					avail = int64(chunk)
				}
				n, rErr := p.file.ReadAt(dataBuf[:avail], part.Offset+curOff)
				if rErr != nil && rErr != io.EOF {
					return written, rErr
				}
				if int64(n) != avail {
					return written, io.ErrUnexpectedEOF
				}
			}
			if err := p.enc.EncodeIdx(dataBuf, idx, parity); err != nil {
				return written, err
			}
		}

		copy(dst[written:written+chunk], parity[p.parityIdx])
		written += chunk
	}

	if written < len(dst) {
		return written, io.EOF
	}
	return written, nil
}

// streamUploadParityShard streams one RS parity shard directly into embedded rclone with zero temp disk.
func streamUploadParityShard(
	ctx context.Context,
	client *rclone.Client,
	parityAt *parityShardReaderAt,
	part SlicePart,
	remoteFile string,
	modTime time.Time,
	tracker *SpeedTracker,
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
		hMD5 := md5.New()
		hSHA := sha256.New()
		reader := &sectionHashReader{
			sec:     io.NewSectionReader(parityAt, 0, part.Length),
			hMD5:    hMD5,
			hSHA:    hSHA,
			done:    &partDone,
			tracker: tracker,
		}
		err := client.RcatStream(ctx, remoteFile, reader, part.Length, modTime)
		if err == nil {
			if partDone.Load() != part.Length {
				lastErr = fmt.Errorf("校验片发送字节数不符（期望 %d / 实发 %d）", part.Length, partDone.Load())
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
	return HashPair{}, fmt.Errorf("流式纠删片上传失败: %w", lastErr)
}

// restoreWithErasureHeal reconstructs a file when 1..P data slices are missing or corrupted
// using systematic Reed-Solomon streaming stripes + os.File.WriteAt (zero extra temp disk, single download pass).
// If any chosen candidate shard turns out to be corrupted mid-stream (SHA-256 mismatch against manifest),
// it automatically blacklists that shard and retries with another surviving parity combination!
func restoreWithErasureHeal(
	ctx context.Context,
	client *rclone.Client,
	remoteDir string,
	chosen *SliceGroup,
	manifest *RemoteManifest,
	outFile *os.File,
	knownBad map[int]bool, // shard index in [0 .. K+P-1]
	stallSec int,
	logs *LogRing,
	emit func(ProgressSnapshot),
) (HashPair, []int, error) {
	if manifest == nil || manifest.ParityShards <= 0 {
		return HashPair{}, nil, errors.New("远端缺少校验清单（.relay.json）或未启用纠删冗余，无法自动自愈缺片")
	}
	K := manifest.DataShards
	P := manifest.ParityShards
	totalShards := K + P
	shardSize := manifest.ShardSize

	enc, err := reedsolomon.New(K, P)
	if err != nil {
		return HashPair{}, nil, fmt.Errorf("初始化 Reed-Solomon 解码器失败: %w", err)
	}

	// Build remote lookup by shard index: [0..K-1] data slices, [K..K+P-1] parity slices.
	type shardMeta struct {
		GlobalIdx int
		Name      string
		Bytes     int64
		ExpSHA256 string
		Present   bool
	}
	meta := make([]shardMeta, totalShards)
	presentData := map[int]RemoteSlice{}
	for _, p := range chosen.Parts {
		presentData[p.Number] = p
	}
	presentParity := map[int]RemoteSlice{}
	for _, p := range chosen.ParityParts {
		presentParity[p.Number] = p
	}

	for i := 0; i < K; i++ {
		ms := manifest.DataSlices[i]
		m := shardMeta{GlobalIdx: i, Name: ms.Name, Bytes: ms.Bytes, ExpSHA256: ms.SHA256}
		if rp, ok := presentData[i+1]; ok && rp.Bytes == ms.Bytes && rp.Name == ms.Name {
			m.Present = true
		}
		meta[i] = m
	}
	for p := 0; p < P; p++ {
		if p >= len(manifest.ParitySlices) {
			break
		}
		ms := manifest.ParitySlices[p]
		m := shardMeta{GlobalIdx: K + p, Name: ms.Name, Bytes: ms.Bytes, ExpSHA256: ms.SHA256}
		if rp, ok := presentParity[p+1]; ok && rp.Bytes == ms.Bytes && rp.Name == ms.Name {
			m.Present = true
		}
		meta[K+p] = m
	}

	if knownBad == nil {
		knownBad = map[int]bool{}
	}

	for attempt := 1; attempt <= P+2; attempt++ {
		if err := ctx.Err(); err != nil {
			return HashPair{}, nil, err
		}

		// Pick K surviving shards (prefer intact data shards first, then parity shards).
		var selected []int
		var missingDataNums []int
		for i := 0; i < K; i++ {
			if meta[i].Present && !knownBad[i] {
				selected = append(selected, i)
			} else {
				missingDataNums = append(missingDataNums, i+1)
			}
		}
		for i := K; i < totalShards && len(selected) < K; i++ {
			if meta[i].Present && !knownBad[i] {
				selected = append(selected, i)
			}
		}
		if len(selected) < K {
			return HashPair{}, nil, fmt.Errorf("可用完好分片不足以纠删自愈（需至少 %d 片，当前仅剩 %d 片完好分片）", K, len(selected))
		}

		logs.Add("启动 Reed-Solomon 纠删自愈（第 %d 次组合）：将重建数据片 %v（共读取 %d 个完好分片，零临时盘）",
			attempt, missingDataNums, K)

		if err := outFile.Truncate(0); err != nil {
			return HashPair{}, nil, fmt.Errorf("重置输出文件失败: %w", err)
		}

		// Open K surviving remote streams
		streams := make([]io.ReadCloser, totalShards)
		shardHashers := make([]hash.Hash, totalShards)
		closeAll := func() {
			for idx, rc := range streams {
				if rc != nil {
					_ = rc.Close()
					streams[idx] = nil
				}
			}
		}

		openFailedIdx := -1
		var openErr error
		for _, idx := range selected {
			rc, err := client.OpenRemote(ctx, strings.TrimRight(remoteDir, "/")+"/"+meta[idx].Name)
			if err != nil {
				openFailedIdx = idx
				openErr = err
				break
			}
			streams[idx] = rc
			shardHashers[idx] = sha256.New()
		}
		if openFailedIdx >= 0 {
			closeAll()
			logs.Add("分片 %s 打开失败（%v），标记为不可用并尝试其他冗余组合", meta[openFailedIdx].Name, openErr)
			knownBad[openFailedIdx] = true
			continue
		}

		// Stream stripes [0, shardSize) across all K open streams in lockstep
		tracker := NewSpeedTracker(manifest.TotalBytes, stallSec)
		lastEmit := time.Now()
		badDuringStream := -1
		var streamErr error

		for off := int64(0); off < shardSize; off += rsStripeSize {
			if err := ctx.Err(); err != nil {
				closeAll()
				return HashPair{}, nil, err
			}
			chunk := int64(rsStripeSize)
			if shardSize-off < chunk {
				chunk = shardSize - off
			}

			shards := make([][]byte, totalShards)
			for _, idx := range selected {
				buf := make([]byte, chunk)
				shardLen := meta[idx].Bytes
				if off < shardLen {
					toRead := chunk
					if shardLen-off < toRead {
						toRead = shardLen - off
					}
					if _, rErr := io.ReadFull(streams[idx], buf[:toRead]); rErr != nil {
						badDuringStream = idx
						streamErr = rErr
						break
					}
					_, _ = shardHashers[idx].Write(buf[:toRead])
				}
				// Tail bytes beyond shardLen (last data shard) remain zero-padded in memory!
				shards[idx] = buf
			}
			if badDuringStream >= 0 {
				break
			}

			if err := enc.ReconstructData(shards); err != nil {
				closeAll()
				return HashPair{}, nil, fmt.Errorf("Reed-Solomon 条带重建失败 (off=%d): %w", off, err)
			}

			// Write each reconstructed data shard stripe directly to its final file offset (zero extra temp disk!)
			var stripeBytes int64
			for d := 0; d < K; d++ {
				dLen := meta[d].Bytes
				if off >= dLen {
					continue
				}
				wLen := chunk
				if dLen-off < wLen {
					wLen = dLen - off
				}
				fileOff := int64(d)*shardSize + off
				if _, wErr := outFile.WriteAt(shards[d][:wLen], fileOff); wErr != nil {
					closeAll()
					return HashPair{}, nil, fmt.Errorf("写入自愈输出文件失败 (off=%d): %w", fileOff, wErr)
				}
				stripeBytes += wLen
			}
			tracker.AddBytes(stripeBytes)

			if time.Since(lastEmit) >= 400*time.Millisecond {
				lastEmit = time.Now()
				done, pct, spd, eta, stalled := tracker.Sample()
				emit(ProgressSnapshot{
					Phase: "heal", Active: true,
					TotalBytes: manifest.TotalBytes, DoneBytes: done, Percent: pct,
					SpeedBps: spd, EtaSec: eta, Stalled: stalled,
					SliceTotal: K,
					Message:    fmt.Sprintf("正在 Reed-Solomon 流式自愈重建分片 %v…", missingDataNums),
				})
			}
		}
		closeAll()

		if badDuringStream >= 0 {
			logs.Add("分片 %s 读取中断（%v），标记为损坏并尝试下一组冗余分片", meta[badDuringStream].Name, streamErr)
			knownBad[badDuringStream] = true
			continue
		}

		// Verify every used shard's streamed SHA-256 against manifest to catch silent in-place corruption!
		corruptFound := false
		for _, idx := range selected {
			if meta[idx].ExpSHA256 == "" {
				continue
			}
			gotSHA := hex.EncodeToString(shardHashers[idx].Sum(nil))
			if gotSHA != meta[idx].ExpSHA256 {
				logs.Add("自愈校验发现静默损坏分片 %s（期望 %s / 实得 %s），已剔除并切换其他冗余片重试",
					meta[idx].Name, meta[idx].ExpSHA256[:12], gotSHA[:12])
				knownBad[idx] = true
				corruptFound = true
			}
		}
		if corruptFound {
			continue
		}

		if err := outFile.Sync(); err != nil {
			return HashPair{}, nil, fmt.Errorf("自愈文件刷盘失败: %w", err)
		}
		if _, err := outFile.Seek(0, io.SeekStart); err != nil {
			return HashPair{}, nil, err
		}
		hp, err := computeReaderHashes(ctx, io.LimitReader(outFile, manifest.TotalBytes))
		if err != nil {
			return HashPair{}, nil, fmt.Errorf("计算自愈文件完整哈希失败: %w", err)
		}
		if manifest.FileSHA256 != "" && hp.SHA256 != manifest.FileSHA256 {
			return HashPair{}, nil, fmt.Errorf("自愈后整文件 SHA-256 不一致（实得 %s / 清单期望 %s）", hp.SHA256, manifest.FileSHA256)
		}
		if manifest.FileMD5 != "" && hp.MD5 != manifest.FileMD5 {
			return HashPair{}, nil, fmt.Errorf("自愈后整文件 MD5 不一致（实得 %s / 清单期望 %s）", hp.MD5, manifest.FileMD5)
		}
		logs.Add("Reed-Solomon 纠删自愈成功！已无损重建分片 %v（SHA-256: %s）", missingDataNums, hp.SHA256)
		return hp, missingDataNums, nil
	}

	return HashPair{}, nil, errors.New("所有纠删冗余组合均无法通过校验，自愈失败")
}

func computeReaderHashes(ctx context.Context, r io.Reader) (HashPair, error) {
	hMD5 := md5.New()
	hSHA := sha256.New()
	buf := make([]byte, 1024*1024)
	for {
		if err := ctx.Err(); err != nil {
			return HashPair{}, err
		}
		n, err := r.Read(buf)
		if n > 0 {
			_, _ = hMD5.Write(buf[:n])
			_, _ = hSHA.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return HashPair{}, err
		}
	}
	return HashPair{
		MD5:    hex.EncodeToString(hMD5.Sum(nil)),
		SHA256: hex.EncodeToString(hSHA.Sum(nil)),
	}, nil
}
