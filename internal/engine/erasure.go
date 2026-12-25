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
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/reedsolomon"

	"rclone-relay/internal/rclone"
)

const (
	rsMinStripeSize = 256 * 1024       // 256 KiB floor
	rsMaxStripeSize = 4 * 1024 * 1024  // 4 MiB ceiling (64x fewer HDD seeks than 64 KiB crypt reads)
	rsRAMBudget     = 16 * 1024 * 1024 // <= 16 MiB reusable stripe buffer budget
	rsAlignUnit     = 64 * 1024        // align to rclone crypt 64 KiB block boundary
	manifestMaxSize = 4 * 1024 * 1024
)

func chooseRSStripeSize(numBuffers int) int {
	if numBuffers <= 0 {
		numBuffers = 1
	}
	sz := rsRAMBudget / numBuffers
	if sz > rsMaxStripeSize {
		sz = rsMaxStripeSize
	}
	if sz < rsMinStripeSize {
		sz = rsMinStripeSize
	}
	sz = (sz / rsAlignUnit) * rsAlignUnit
	if sz < rsMinStripeSize {
		sz = rsMinStripeSize
	}
	return sz
}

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
	VerifyMode   string          `json:"verify_mode,omitempty"`
	FileMD5      string          `json:"file_md5,omitempty"`
	FileSHA256   string          `json:"file_sha256,omitempty"`
	CreatedAt    string          `json:"created_at"`
	DataSlices   []ManifestShard `json:"data_slices"`
	ParitySlices []ManifestShard `json:"parity_slices,omitempty"`
}

type ManifestShard struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	Bytes    int64  `json:"bytes"`
	MD5      string `json:"md5,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	Verified bool   `json:"verified,omitempty"`
}

func manifestFileName(fileName string) string {
	return fileName + ".relay.json"
}

func validateRemoteManifest(m *RemoteManifest, expectedFileName string) error {
	if m == nil {
		return errors.New("远端校验清单为空")
	}
	if m.DataShards <= 0 || m.ParityShards < 0 || m.DataShards+m.ParityShards > 256 {
		return fmt.Errorf("远端校验清单分片数无效 (data=%d, parity=%d)", m.DataShards, m.ParityShards)
	}
	if m.ShardSize <= 0 || m.TotalBytes <= 0 {
		return fmt.Errorf("远端校验清单大小字段无效 (total=%d, shard=%d)", m.TotalBytes, m.ShardSize)
	}
	if expectedFileName != "" && m.FileName != "" && m.FileName != expectedFileName {
		return fmt.Errorf("远端校验清单文件名不匹配 (清单=%s, 期望=%s)", m.FileName, expectedFileName)
	}
	if len(m.DataSlices) != m.DataShards {
		return fmt.Errorf("远端校验清单数据片条目数不符 (%d != %d)", len(m.DataSlices), m.DataShards)
	}
	if m.ParityShards > 0 && len(m.ParitySlices) != m.ParityShards {
		return fmt.Errorf("远端校验清单纠删片条目数不符 (%d != %d)", len(m.ParitySlices), m.ParityShards)
	}
	var sum int64
	for i, ds := range m.DataSlices {
		if strings.TrimSpace(ds.Name) == "" {
			return fmt.Errorf("远端校验清单第 %d 个数据片名称为空", i+1)
		}
		if ds.Bytes < 0 || ds.Bytes > m.ShardSize {
			return fmt.Errorf("远端校验清单数据片 %s 大小越界 (%d / shard=%d)", ds.Name, ds.Bytes, m.ShardSize)
		}
		if i < m.DataShards-1 && ds.Bytes != m.ShardSize {
			return fmt.Errorf("远端校验清单非末尾数据片 %s 大小与分片规格不符 (%d != %d)", ds.Name, ds.Bytes, m.ShardSize)
		}
		sum += ds.Bytes
	}
	if sum != m.TotalBytes {
		return fmt.Errorf("远端校验清单各分片大小之和与总大小不符 (%d != %d)", sum, m.TotalBytes)
	}
	for p, ps := range m.ParitySlices {
		if strings.TrimSpace(ps.Name) == "" {
			return fmt.Errorf("远端校验清单第 %d 个纠删片名称为空", p+1)
		}
		if ps.Bytes != m.ShardSize {
			return fmt.Errorf("远端校验清单纠删片 %s 大小不符 (%d != %d)", ps.Name, ps.Bytes, m.ShardSize)
		}
	}
	return nil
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
	if err := validateRemoteManifest(&m, fileName); err != nil {
		return nil, fmt.Errorf("%s 校验失败: %w", manifestFileName(fileName), err)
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
// on the fly directly from the local source file using reusable cached stripes (<= 16 MiB RAM, zero temp disk).
// The large stripe cache amortizes HDD seeks by 64x when rclone/crypt reads in 32-64 KiB chunks, while
// random Range-sampling reads compute only the exact requested window.
type parityShardReaderAt struct {
	mu          sync.Mutex
	file        *os.File
	parts       []SlicePart
	enc         reedsolomon.Encoder
	parityCnt   int
	parityIdx   int   // 0-based parity shard index
	shardSize   int64 // logical shard length (parts[0].Length)
	stripeSize  int
	dataBuf     []byte
	parityBufs  [][]byte
	parityViews [][]byte
	cachedStart int64
	cachedEnd   int64 // exclusive; cachedEnd <= cachedStart means empty
}

func newParityShardReaderAt(file *os.File, plan SlicePlan, parityIdx int) (*parityShardReaderAt, error) {
	if plan.PartCount <= 0 || plan.ParityShards <= 0 || parityIdx < 0 || parityIdx >= plan.ParityShards {
		return nil, errors.New("无效的纠删冗余分片参数")
	}
	enc, err := reedsolomon.New(plan.PartCount, plan.ParityShards)
	if err != nil {
		return nil, fmt.Errorf("初始化 Reed-Solomon 编码器失败: %w", err)
	}
	stripeSize := chooseRSStripeSize(plan.ParityShards + 1)
	parityBufs := make([][]byte, plan.ParityShards)
	for i := range parityBufs {
		parityBufs[i] = make([]byte, stripeSize)
	}
	return &parityShardReaderAt{
		file:        file,
		parts:       plan.Parts,
		enc:         enc,
		parityCnt:   plan.ParityShards,
		parityIdx:   parityIdx,
		shardSize:   plan.Parts[0].Length,
		stripeSize:  stripeSize,
		dataBuf:     make([]byte, stripeSize),
		parityBufs:  parityBufs,
		parityViews: make([][]byte, plan.ParityShards),
	}, nil
}

func (p *parityShardReaderAt) ReadAt(dst []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if off >= p.shardSize {
		return 0, io.EOF
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	want := len(dst)
	if int64(want) > p.shardSize-off {
		want = int(p.shardSize - off)
	}

	written := 0
	for written < want {
		curOff := off + int64(written)

		// Serve directly from cached stripe on sequential 32-64 KiB reads (zero disk I/O, zero GC)
		if curOff >= p.cachedStart && curOff < p.cachedEnd {
			rel := int(curOff - p.cachedStart)
			avail := int(p.cachedEnd - curOff)
			n := minInt(want-written, avail)
			copy(dst[written:written+n], p.parityBufs[p.parityIdx][rel:rel+n])
			written += n
			continue
		}

		// Sequential streaming reads fill the full stripeSize (up to 4 MiB) to amortize HDD seeks;
		// random Range-sampling jumps compute only the exact requested window.
		sequential := curOff == 0 || curOff == p.cachedEnd || (want-written) >= p.stripeSize
		chunk := want - written
		if sequential || chunk > p.stripeSize {
			chunk = p.stripeSize
		}
		if int64(chunk) > p.shardSize-curOff {
			chunk = int(p.shardSize - curOff)
		}

		for j := 0; j < p.parityCnt; j++ {
			v := p.parityBufs[j][:chunk]
			clear(v)
			p.parityViews[j] = v
		}
		db := p.dataBuf[:chunk]

		for idx, part := range p.parts {
			if curOff >= part.Length {
				// Zero-padded tail contributes 0 in GF(2^8), so EncodeIdx is a mathematical no-op.
				continue
			}
			avail := part.Length - curOff
			if avail > int64(chunk) {
				avail = int64(chunk)
			}
			n, rErr := p.file.ReadAt(db[:avail], part.Offset+curOff)
			if rErr != nil && rErr != io.EOF {
				p.cachedEnd = 0
				return written, rErr
			}
			if int64(n) != avail {
				p.cachedEnd = 0
				return written, io.ErrUnexpectedEOF
			}
			if avail < int64(chunk) {
				clear(db[avail:])
			}
			if err := p.enc.EncodeIdx(db, idx, p.parityViews); err != nil {
				p.cachedEnd = 0
				return written, err
			}
		}

		p.cachedStart = curOff
		p.cachedEnd = curOff + int64(chunk)

		n := minInt(want-written, chunk)
		copy(dst[written:written+n], p.parityViews[p.parityIdx][:n])
		written += n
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
// using systematic Reed-Solomon streaming stripes + os.File.WriteAt (zero extra temp disk).
//   - Reuses any data slices in verifiedLocalData already written & SHA-256 verified in outFile (saves download quota!)
//   - Uses bounded concurrency (<= min(8, client.Transfers)) via striped Range reads when remote shards > maxConc,
//     preventing rate-limit/429 cascades on consumer WebDAV gateways, with clean streaming fallback if Range is unsupported.
//   - Reuses stripe buffers across the whole file (zero per-stripe GC churn).
//   - Verifies every remote shard's SHA-256 against manifest and switches to surviving parity combinations on corruption.
func restoreWithErasureHeal(
	ctx context.Context,
	client *rclone.Client,
	remoteDir string,
	chosen *SliceGroup,
	manifest *RemoteManifest,
	outFile *os.File,
	knownBad map[int]bool,
	verifiedLocalData map[int]bool,
	stallSec int,
	logs *LogRing,
	emit func(ProgressSnapshot),
) (HashPair, []int, error) {
	if manifest == nil || manifest.ParityShards <= 0 {
		return HashPair{}, nil, errors.New("远端缺少校验清单（.relay.json）或未启用纠删冗余，无法自动自愈缺片")
	}
	if err := validateRemoteManifest(manifest, chosen.SuggestedName); err != nil {
		return HashPair{}, nil, fmt.Errorf("远端校验清单无效，无法安全执行纠删自愈: %w", err)
	}

	K := manifest.DataShards
	P := manifest.ParityShards
	totalShards := K + P
	shardSize := manifest.ShardSize

	enc, err := reedsolomon.New(K, P)
	if err != nil {
		return HashPair{}, nil, fmt.Errorf("初始化 Reed-Solomon 解码器失败: %w", err)
	}

	type shardMeta struct {
		GlobalIdx   int
		Name        string
		Bytes       int64
		ExpSHA256   string
		Present     bool
		LocalIntact bool
	}
	meta := make([]shardMeta, totalShards)

	// Match remote files strictly by exact Name (never by Number alone) so stale shards from
	// another scheme cannot shadow valid manifest shards.
	presentDataByName := map[string]RemoteSlice{}
	for _, p := range chosen.Parts {
		presentDataByName[p.Name] = p
	}
	presentParityByName := map[string]RemoteSlice{}
	for _, p := range chosen.ParityParts {
		presentParityByName[p.Name] = p
	}

	for i := 0; i < K; i++ {
		ms := manifest.DataSlices[i]
		m := shardMeta{GlobalIdx: i, Name: ms.Name, Bytes: ms.Bytes, ExpSHA256: ms.SHA256}
		if verifiedLocalData != nil && verifiedLocalData[i] {
			m.Present = true
			m.LocalIntact = true
		} else if rp, ok := presentDataByName[ms.Name]; ok && rp.Bytes == ms.Bytes {
			m.Present = true
		}
		meta[i] = m
	}
	for p := 0; p < P; p++ {
		ms := manifest.ParitySlices[p]
		m := shardMeta{GlobalIdx: K + p, Name: ms.Name, Bytes: ms.Bytes, ExpSHA256: ms.SHA256}
		if rp, ok := presentParityByName[ms.Name]; ok && rp.Bytes == ms.Bytes {
			m.Present = true
		}
		meta[K+p] = m
	}

	if knownBad == nil {
		knownBad = map[int]bool{}
	}
	hasLocalIntact := false
	for i := 0; i < K; i++ {
		if meta[i].LocalIntact {
			hasLocalIntact = true
			break
		}
	}

	maxConc := minInt(8, maxInt(1, client.Transfers))
	stripeSize := chooseRSStripeSize(totalShards)
	pool := make([][]byte, totalShards)
	for i := 0; i < totalShards; i++ {
		pool[i] = make([]byte, stripeSize)
	}
	rangeDisabled := false

	for attempt := 1; attempt <= P+2; attempt++ {
		if err := ctx.Err(); err != nil {
			return HashPair{}, nil, err
		}

		// Pick K surviving shards: prefer already-verified local data slices first, then other intact data, then parity.
		var selected []int
		var remoteSelected []int
		var localReused []int
		var missingDataNums []int

		for i := 0; i < K; i++ {
			if meta[i].LocalIntact && !knownBad[i] {
				selected = append(selected, i)
				localReused = append(localReused, i+1)
			}
		}
		for i := 0; i < K; i++ {
			if meta[i].LocalIntact {
				continue
			}
			if meta[i].Present && !knownBad[i] {
				selected = append(selected, i)
				remoteSelected = append(remoteSelected, i)
			} else {
				missingDataNums = append(missingDataNums, i+1)
			}
		}
		for i := K; i < totalShards && len(selected) < K; i++ {
			if meta[i].Present && !knownBad[i] {
				selected = append(selected, i)
				remoteSelected = append(remoteSelected, i)
			}
		}
		if len(selected) < K {
			return HashPair{}, nil, fmt.Errorf("可用完好分片不足以纠删自愈（需至少 %d 片，当前仅剩 %d 片完好分片）", K, len(selected))
		}

		useBoundedRange := !rangeDisabled && len(remoteSelected) > maxConc
		modeDesc := fmt.Sprintf("并发流 %d 条", len(remoteSelected))
		if useBoundedRange {
			modeDesc = fmt.Sprintf("有界并发 %d 路 Range 条带（避免触发网盘连接上限）", maxConc)
		}
		if len(localReused) > 0 {
			logs.Add("启动 Reed-Solomon 纠删自愈（第 %d 次组合）：重建数据片 %v（复用本地已校验 %d 片 + 拉取云端 %d 片，%s）",
				attempt, missingDataNums, len(localReused), len(remoteSelected), modeDesc)
		} else {
			logs.Add("启动 Reed-Solomon 纠删自愈（第 %d 次组合）：重建数据片 %v（拉取云端 %d 片，%s，零临时盘）",
				attempt, missingDataNums, len(remoteSelected), modeDesc)
		}

		if !hasLocalIntact {
			if err := outFile.Truncate(0); err != nil {
				return HashPair{}, nil, fmt.Errorf("重置输出文件失败: %w", err)
			}
		}

		streams := make([]io.ReadCloser, totalShards)
		shardHashers := make([]hash.Hash, totalShards)
		for _, idx := range remoteSelected {
			shardHashers[idx] = sha256.New()
		}
		closeAll := func() {
			for idx, rc := range streams {
				if rc != nil {
					_ = rc.Close()
					streams[idx] = nil
				}
			}
		}

		if !useBoundedRange {
			openFailedIdx := -1
			var openErr error
			for _, idx := range remoteSelected {
				if err := ctx.Err(); err != nil {
					closeAll()
					return HashPair{}, nil, err
				}
				rc, err := client.OpenRemote(ctx, strings.TrimRight(remoteDir, "/")+"/"+meta[idx].Name)
				if err != nil {
					openFailedIdx = idx
					openErr = err
					break
				}
				streams[idx] = rc
			}
			if openFailedIdx >= 0 {
				closeAll()
				if ctx.Err() != nil {
					return HashPair{}, nil, ctx.Err()
				}
				logs.Add("分片 %s 打开失败（%v），标记为不可用并尝试其他冗余组合", meta[openFailedIdx].Name, openErr)
				knownBad[openFailedIdx] = true
				continue
			}
		}

		selectedSet := make([]bool, totalShards)
		for _, idx := range selected {
			selectedSet[idx] = true
		}

		tracker := NewSpeedTracker(manifest.TotalBytes, stallSec)
		lastEmit := time.Now()
		badDuringStream := -1
		var streamErr error
		fallbackToStream := false

		for off := int64(0); off < shardSize; off += int64(stripeSize) {
			if err := ctx.Err(); err != nil {
				closeAll()
				return HashPair{}, nil, err
			}
			chunk := int64(stripeSize)
			if shardSize-off < chunk {
				chunk = shardSize - off
			}

			shards := make([][]byte, totalShards)
			for i := 0; i < totalShards; i++ {
				if !selectedSet[i] {
					shards[i] = pool[i][:0] // reuse backing capacity inside ReconstructData
				}
			}

			// 1) Read any locally reused intact data slices directly from outFile (zero network cost)
			for _, idx := range selected {
				if !meta[idx].LocalIntact {
					continue
				}
				buf := pool[idx][:chunk]
				shardLen := meta[idx].Bytes
				var toRead int64
				if off < shardLen {
					toRead = minInt64(chunk, shardLen-off)
					n, rErr := outFile.ReadAt(buf[:toRead], int64(idx)*shardSize+off)
					if (rErr != nil && rErr != io.EOF) || int64(n) != toRead {
						closeAll()
						return HashPair{}, nil, fmt.Errorf("读取本地已缓存分片 %s 失败: %v", meta[idx].Name, rErr)
					}
				}
				if toRead < chunk {
					clear(buf[toRead:chunk])
				}
				shards[idx] = buf
			}

			// 2) Fetch remote shards (either bounded-concurrency Range stripes or <= maxConc streams)
			if useBoundedRange {
				var wg sync.WaitGroup
				sem := make(chan struct{}, maxConc)
				var errMu sync.Mutex
				stripeCtx, cancelStripe := context.WithCancel(ctx)
				for _, idx := range remoteSelected {
					shardLen := meta[idx].Bytes
					buf := pool[idx][:chunk]
					if off >= shardLen {
						clear(buf)
						shards[idx] = buf
						continue
					}
					toRead := minInt64(chunk, shardLen-off)
					wg.Add(1)
					go func(sIdx int, dstBuf []byte, want int64) {
						defer wg.Done()
						select {
						case sem <- struct{}{}:
							defer func() { <-sem }()
						case <-stripeCtx.Done():
							return
						}
						if stripeCtx.Err() != nil {
							return
						}
						rPath := strings.TrimRight(remoteDir, "/") + "/" + meta[sIdx].Name
						got, rErr := client.ReadRemoteRange(stripeCtx, rPath, off, want)
						if rErr != nil {
							errMu.Lock()
							if errors.Is(rErr, rclone.ErrRangeNotSupported) {
								fallbackToStream = true
							}
							if badDuringStream < 0 {
								badDuringStream = sIdx
								streamErr = rErr
								cancelStripe()
							}
							errMu.Unlock()
							return
						}
						copy(dstBuf[:want], got)
						if want < chunk {
							clear(dstBuf[want:chunk])
						}
						_, _ = shardHashers[sIdx].Write(dstBuf[:want])
					}(idx, buf, toRead)
					shards[idx] = buf
				}
				wg.Wait()
				cancelStripe()
				if fallbackToStream {
					break
				}
				if badDuringStream >= 0 {
					break
				}
			} else {
				for _, idx := range remoteSelected {
					buf := pool[idx][:chunk]
					shardLen := meta[idx].Bytes
					var toRead int64
					if off < shardLen {
						toRead = minInt64(chunk, shardLen-off)
						if _, rErr := io.ReadFull(streams[idx], buf[:toRead]); rErr != nil {
							badDuringStream = idx
							streamErr = rErr
							break
						}
						_, _ = shardHashers[idx].Write(buf[:toRead])
					}
					if toRead < chunk {
						clear(buf[toRead:chunk])
					}
					shards[idx] = buf
				}
				if badDuringStream >= 0 {
					break
				}
			}

			if err := enc.ReconstructData(shards); err != nil {
				closeAll()
				return HashPair{}, nil, fmt.Errorf("Reed-Solomon 条带重建失败 (off=%d): %w", off, err)
			}

			// Write reconstructed / non-local data slices directly to final file offsets (zero extra temp disk)
			var stripeBytes int64
			for d := 0; d < K; d++ {
				dLen := meta[d].Bytes
				if off >= dLen {
					continue
				}
				wLen := minInt64(chunk, dLen-off)
				if !meta[d].LocalIntact {
					fileOff := int64(d)*shardSize + off
					if _, wErr := outFile.WriteAt(shards[d][:wLen], fileOff); wErr != nil {
						closeAll()
						return HashPair{}, nil, fmt.Errorf("写入自愈输出文件失败 (off=%d): %w", fileOff, wErr)
					}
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

		if fallbackToStream {
			logs.Add("提示：远端不支持 Range 区间读取，自动回退为顺序流式自愈模式")
			rangeDisabled = true
			attempt-- // do not count fallback switch against parity combination budget
			continue
		}
		if ctx.Err() != nil {
			return HashPair{}, nil, ctx.Err()
		}
		if badDuringStream >= 0 {
			logs.Add("分片 %s 读取中断（%v），标记为不可用并尝试下一组冗余分片", meta[badDuringStream].Name, streamErr)
			knownBad[badDuringStream] = true
			continue
		}

		// Verify every remotely fetched shard's streamed SHA-256 against manifest to catch silent corruption!
		corruptFound := false
		for _, idx := range remoteSelected {
			if meta[idx].ExpSHA256 == "" {
				continue
			}
			gotSHA := hex.EncodeToString(shardHashers[idx].Sum(nil))
			if gotSHA != meta[idx].ExpSHA256 {
				logs.Add("自愈校验发现静默损坏分片 %s（期望 %s / 实得 %s），已剔除并切换其他冗余片重试",
					meta[idx].Name, shortHash(meta[idx].ExpSHA256), shortHash(gotSHA))
				knownBad[idx] = true
				corruptFound = true
			}
		}
		if corruptFound {
			continue
		}

		if err := outFile.Truncate(manifest.TotalBytes); err != nil {
			return HashPair{}, nil, fmt.Errorf("截断自愈文件至精确长度失败: %w", err)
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

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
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
