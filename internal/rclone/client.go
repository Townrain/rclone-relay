package rclone

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	rclonefs "github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	rcloneconfig "github.com/rclone/rclone/fs/config"
	"github.com/rclone/rclone/fs/hash"
	"github.com/rclone/rclone/fs/operations"

	"rclone-relay/internal/config"
)

var (
	accountingInitOnce sync.Once
	bwMu               sync.Mutex
	lastAppliedBw      string
)

// Client runs rclone operations directly in-process using the embedded Go rclone library.
// Zero external rclone.exe binary, zero child processes, zero --rc TCP port, zero %APPDATA% writes.
type Client struct {
	ConfigPath      string
	ConfigPassword  string
	CacheDir        string
	BandwidthLimit  string
	Transfers       int
	Retries         int
	LowLevelRetries int
	TimeoutSec      int
	ContimeoutSec   int
}

// NewClient initializes an in-process rclone client.
// binaryPath is ignored (kept only for backward compatibility during transition) because rclone is built-in.
func NewClient(_ string, configPath, cacheDir string, tf config.TransferConfig) (*Client, error) {
	bw, err := config.NormalizeBandwidth(tf.BandwidthLimit)
	if err != nil {
		return nil, err
	}
	transfers := tf.Transfers
	if transfers <= 0 {
		transfers = 3
	}
	retries := tf.Retries
	if retries <= 0 {
		retries = 10
	}
	llRetries := tf.LowLevelRetries
	if llRetries <= 0 {
		llRetries = 20
	}
	timeout := tf.TimeoutSec
	if timeout <= 0 {
		timeout = 600
	}
	conTimeout := tf.ContimeoutSec
	if conTimeout <= 0 {
		conTimeout = 60
	}

	c := &Client{
		ConfigPath:      strings.TrimSpace(configPath),
		CacheDir:        strings.TrimSpace(cacheDir),
		BandwidthLimit:  bw,
		Transfers:       transfers,
		Retries:         retries,
		LowLevelRetries: llRetries,
		TimeoutSec:      timeout,
		ContimeoutSec:   conTimeout,
	}
	if err := c.ensureConfigLoaded(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Client) ensureConfigLoaded() error {
	accountingInitOnce.Do(func() {
		accounting.Start(context.Background())
	})
	if c.CacheDir != "" {
		_ = os.MkdirAll(c.CacheDir, 0o755)
		_ = rcloneconfig.SetCacheDir(c.CacheDir)
	}

	sess := ActiveSession()
	loadedPath, _, _ := sess.Info()
	if c.ConfigPath != "" {
		if !SamePath(loadedPath, c.ConfigPath) {
			if _, err := sess.LoadFile(c.ConfigPath, c.ConfigPassword); err != nil {
				return err
			}
		}
	} else if loadedPath == "" {
		sess.LoadEmpty()
	}
	return nil
}

// SamePath compares two filesystem paths cleanly after Abs+Clean normalization.
func SamePath(a, b string) bool {
	if a == b {
		return true
	}
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	aa, e1 := filepath.Abs(strings.TrimSpace(a))
	bb, e2 := filepath.Abs(strings.TrimSpace(b))
	if e1 != nil || e2 != nil {
		return false
	}
	aa = filepath.Clean(aa)
	bb = filepath.Clean(bb)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(aa, bb)
	}
	return aa == bb
}

func (c *Client) withContext(ctx context.Context) (context.Context, error) {
	if err := c.ensureConfigLoaded(); err != nil {
		return nil, err
	}
	nctx, ci := rclonefs.AddConfig(ctx)
	ci.Transfers = c.Transfers
	ci.Checkers = maxInt(2, c.Transfers)
	ci.Retries = c.Retries
	ci.LowLevelRetries = c.LowLevelRetries
	ci.Timeout = rclonefs.Duration(time.Duration(c.TimeoutSec) * time.Second)
	ci.ConnectTimeout = rclonefs.Duration(time.Duration(c.ContimeoutSec) * time.Second)

	var tt rclonefs.BwTimetable
	if c.BandwidthLimit != "" {
		if err := tt.Set(c.BandwidthLimit); err != nil {
			return nil, fmt.Errorf("无效限速表达式 %q: %w", c.BandwidthLimit, err)
		}
	} else {
		_ = tt.Set("off")
	}
	ci.BwLimit = tt
	bwKey := c.BandwidthLimit
	if bwKey == "" {
		bwKey = "off"
	}
	bwMu.Lock()
	if bwKey != lastAppliedBw {
		accounting.TokenBucket.SetBwLimit(tt.LimitAt(time.Now()).Bandwidth)
		lastAppliedBw = bwKey
	}
	bwMu.Unlock()
	return nctx, nil
}

// Version returns the embedded rclone library version.
func (c *Client) Version(_ context.Context) (string, error) {
	return "rclone " + rclonefs.Version + " (内置 Go 引擎)", nil
}

// EmbeddedVersion returns the embedded rclone version string without requiring a Client.
func EmbeddedVersion() string {
	return "rclone " + rclonefs.Version + " (内置 Go 引擎)"
}

// LsfEntry represents one remote file entry.
type LsfEntry struct {
	Path string
	Size int64
}

// LsfFiles lists files in remoteDir (files only, non-recursive).
func (c *Client) LsfFiles(ctx context.Context, remoteDir string) ([]LsfEntry, error) {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return nil, err
	}
	target := strings.TrimRight(remoteDir, "/")
	f, err := rclonefs.NewFs(rctx, target)
	if err != nil {
		return nil, fmt.Errorf("打开远端目录失败 (%s): %w", target, err)
	}
	entries, err := f.List(rctx, "")
	if err != nil {
		if errors.Is(err, rclonefs.ErrorDirNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("列举远端目录失败 (%s): %w", target, err)
	}
	var out []LsfEntry
	for _, e := range entries {
		if obj, ok := e.(rclonefs.Object); ok {
			out = append(out, LsfEntry{
				Path: obj.Remote(),
				Size: obj.Size(),
			})
		}
	}
	return out, nil
}

// splitRemoteFile splits "remote:dir/file.ext" into ("remote:dir", "file.ext").
func splitRemoteFile(remoteFile string) (string, string) {
	clean := strings.TrimRight(remoteFile, "/")
	colon := strings.IndexByte(clean, ':')
	lastSlash := strings.LastIndexByte(clean, '/')
	if lastSlash > colon {
		return clean[:lastSlash], clean[lastSlash+1:]
	}
	if colon >= 0 {
		return clean[:colon+1], clean[colon+1:]
	}
	return "", clean
}

// RemoteMD5 queries the MD5 hash of a remote file if supported by the backend.
// Returns ("", nil) when the backend omits MD5 (e.g. crypt/WebDAV/small chunker).
func (c *Client) RemoteMD5(ctx context.Context, remoteFile string) (string, error) {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return "", err
	}
	dir, name := splitRemoteFile(remoteFile)
	f, err := rclonefs.NewFs(rctx, dir)
	if err != nil {
		return "", err
	}
	obj, err := f.NewObject(rctx, name)
	if err != nil {
		return "", err
	}
	digest, err := obj.Hash(rctx, hash.MD5)
	if err != nil {
		return "", err
	}
	digest = strings.ToLower(strings.TrimSpace(digest))
	if len(digest) == 32 && isHex(digest) {
		return digest, nil
	}
	return "", nil
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

// SizeInfo holds object count and total bytes.
type SizeInfo struct {
	Count int64 `json:"count"`
	Bytes int64 `json:"bytes"`
}

// Size counts total objects and bytes under target.
func (c *Client) Size(ctx context.Context, target string) (SizeInfo, error) {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return SizeInfo{}, err
	}
	f, err := rclonefs.NewFs(rctx, target)
	if err != nil {
		return SizeInfo{}, fmt.Errorf("打开远端失败 (%s): %w", target, err)
	}
	objs, sz, _, err := operations.Count(rctx, f)
	if err != nil {
		return SizeInfo{}, fmt.Errorf("统计远端容量失败 (%s): %w", target, err)
	}
	return SizeInfo{Count: objs, Bytes: sz}, nil
}

// Mkdir ensures remoteDir exists on the remote.
func (c *Client) Mkdir(ctx context.Context, remoteDir string) error {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return err
	}
	f, err := rclonefs.NewFs(rctx, strings.TrimRight(remoteDir, "/"))
	if err != nil {
		return err
	}
	return f.Mkdir(rctx, "")
}

// ProbeWritable writes a zero-byte probe object and immediately removes it to verify real write access.
func (c *Client) ProbeWritable(ctx context.Context, remoteDir, probeName string) error {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return err
	}
	f, err := rclonefs.NewFs(rctx, strings.TrimRight(remoteDir, "/"))
	if err != nil {
		return err
	}
	obj, err := operations.RcatSize(rctx, f, probeName, io.NopCloser(bytes.NewReader(nil)), 0, time.Now(), nil)
	if err != nil {
		return err
	}
	if obj != nil {
		_ = obj.Remove(rctx)
	}
	return nil
}

// RcatStream uploads an exact-length stream directly to remoteFile in-process (zero temp disk).
func (c *Client) RcatStream(ctx context.Context, remoteFile string, r io.Reader, size int64, modTime time.Time) error {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return err
	}
	dir, name := splitRemoteFile(remoteFile)
	fdst, err := rclonefs.NewFs(rctx, dir)
	if err != nil {
		return fmt.Errorf("打开目标远端失败 (%s): %w", dir, err)
	}
	_, err = operations.RcatSize(rctx, fdst, name, io.NopCloser(r), size, modTime, nil)
	return err
}

// ErrRangeNotSupported signals that the remote backend rejected or does not support HTTP Range reads.
var ErrRangeNotSupported = errors.New("远端存储不支持 HTTP Range 区间读取")

func isRangeUnsupportedErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, rclonefs.ErrorRangeIgnored) || errors.Is(err, rclonefs.ErrorNotImplemented) || errors.Is(err, ErrRangeNotSupported) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "server ignored requested range") ||
		strings.Contains(low, "expected 206") ||
		strings.Contains(low, "status 206") ||
		strings.Contains(low, "did not return 206") ||
		strings.Contains(low, "didn't get 206") ||
		strings.Contains(low, "not support range") ||
		strings.Contains(low, "range requests") ||
		strings.Contains(low, "partial content") ||
		strings.Contains(low, "seek not supported")
}

// StatRemote inspects a single remote object directly via NewObject (bypassing directory listing caches)
// with bounded backoff retries to tolerate eventual-consistency lag or transient 5xx on WebDAV gateways.
func (c *Client) StatRemote(ctx context.Context, remoteFile string) (int64, error) {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return 0, err
	}
	dir, name := splitRemoteFile(remoteFile)
	attempts := minInt(4, maxInt(1, c.Retries))
	var lastErr error
	for i := 0; i < attempts; i++ {
		if rctx.Err() != nil {
			return 0, rctx.Err()
		}
		f, fErr := rclonefs.NewFs(rctx, dir)
		if fErr != nil {
			lastErr = fmt.Errorf("打开远端失败 (%s): %w", dir, fErr)
		} else {
			obj, oErr := f.NewObject(rctx, name)
			if oErr == nil {
				return obj.Size(), nil
			}
			lastErr = oErr
		}
		if rctx.Err() != nil {
			return 0, rctx.Err()
		}
		if i+1 < attempts {
			wait := time.Duration(minInt(5, i+1)) * time.Second
			select {
			case <-rctx.Done():
				return 0, rctx.Err()
			case <-time.After(wait):
			}
		}
	}
	return 0, lastErr
}

// ReadRemoteRange reads exact [offset, offset+length) bytes from a remote object using native Range seek
// with bounded retries for transient transport drops.
// Works transparently through rclone crypt (64 KiB block seek), WebDAV, S3, SFTP, local, etc.
func (c *Client) ReadRemoteRange(ctx context.Context, remoteFile string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("无效的区间读取参数: offset=%d length=%d", offset, length)
	}
	if length == 0 {
		return nil, nil
	}
	rctx, err := c.withContext(ctx)
	if err != nil {
		return nil, err
	}
	dir, name := splitRemoteFile(remoteFile)
	attempts := minInt(4, maxInt(1, c.Retries))
	var lastErr error
	for i := 0; i < attempts; i++ {
		if rctx.Err() != nil {
			return nil, rctx.Err()
		}
		f, fErr := rclonefs.NewFs(rctx, dir)
		if fErr != nil {
			lastErr = fmt.Errorf("打开远端失败 (%s): %w", dir, fErr)
		} else {
			obj, oErr := f.NewObject(rctx, name)
			if oErr != nil {
				lastErr = fmt.Errorf("查找远端文件失败 (%s): %w", remoteFile, oErr)
			} else if sz := obj.Size(); sz >= 0 && offset+length > sz {
				return nil, fmt.Errorf("远端文件大小不足（需读取至 %d，实有 %d）", offset+length, sz)
			} else {
				rc, openErr := obj.Open(rctx, &rclonefs.RangeOption{Start: offset, End: offset + length - 1})
				if openErr != nil {
					if isRangeUnsupportedErr(openErr) {
						return nil, fmt.Errorf("%w (%s): %v", ErrRangeNotSupported, remoteFile, openErr)
					}
					lastErr = fmt.Errorf("打开远端区间流失败 (%s [%d..%d]): %w", remoteFile, offset, offset+length-1, openErr)
				} else {
					limited := &bwLimitedReader{rc: rc}
					buf := make([]byte, length)
					_, rErr := io.ReadFull(limited, buf)
					_ = rc.Close()
					if rErr == nil {
						return buf, nil
					}
					if isRangeUnsupportedErr(rErr) {
						return nil, fmt.Errorf("%w (%s): %v", ErrRangeNotSupported, remoteFile, rErr)
					}
					lastErr = fmt.Errorf("读取远端区间失败 (%s [%d+%d]): %w", remoteFile, offset, length, rErr)
				}
			}
		}
		if rctx.Err() != nil {
			return nil, rctx.Err()
		}
		if i+1 < attempts {
			wait := time.Duration(minInt(5, i+1)) * time.Second
			select {
			case <-rctx.Done():
				return nil, rctx.Err()
			case <-time.After(wait):
			}
		}
	}
	return nil, lastErr
}

// ReadRemoteBytes reads a small remote file (such as a .relay.json manifest) into memory, capped at maxBytes.
func (c *Client) ReadRemoteBytes(ctx context.Context, remoteFile string, maxBytes int64) ([]byte, error) {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return nil, err
	}
	dir, name := splitRemoteFile(remoteFile)
	f, err := rclonefs.NewFs(rctx, dir)
	if err != nil {
		return nil, err
	}
	obj, err := f.NewObject(rctx, name)
	if err != nil {
		if errors.Is(err, rclonefs.ErrorObjectNotFound) || errors.Is(err, rclonefs.ErrorDirNotFound) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	if maxBytes > 0 && obj.Size() > maxBytes {
		return nil, fmt.Errorf("远端清单体积超出限制 (%d > %d)", obj.Size(), maxBytes)
	}
	rc, err := operations.NewReOpen(rctx, obj, c.LowLevelRetries)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if maxBytes > 0 {
		data, rErr := io.ReadAll(io.LimitReader(rc, maxBytes+1))
		if rErr != nil {
			return nil, rErr
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("远端清单体积超出限制 (> %d 字节)", maxBytes)
		}
		return data, nil
	}
	return io.ReadAll(rc)
}

// WriteRemoteBytes uploads a small byte buffer (such as a .relay.json manifest) directly to remoteFile.
func (c *Client) WriteRemoteBytes(ctx context.Context, remoteFile string, data []byte) error {
	return c.RcatStream(ctx, remoteFile, bytes.NewReader(data), int64(len(data)), time.Now())
}

// OpenRemote opens a resilient auto-reopening stream for a remote file (zero temp disk).
func (c *Client) OpenRemote(ctx context.Context, remoteFile string) (io.ReadCloser, error) {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return nil, err
	}
	dir, name := splitRemoteFile(remoteFile)
	f, err := rclonefs.NewFs(rctx, dir)
	if err != nil {
		return nil, fmt.Errorf("打开远端失败 (%s): %w", dir, err)
	}
	obj, err := f.NewObject(rctx, name)
	if err != nil {
		return nil, fmt.Errorf("查找远端文件失败 (%s): %w", remoteFile, err)
	}
	reopen, err := operations.NewReOpen(rctx, obj, c.LowLevelRetries)
	if err != nil {
		return nil, fmt.Errorf("打开远端读取流失败 (%s): %w", remoteFile, err)
	}
	return &bwLimitedReader{rc: reopen}, nil
}

// bwLimitedReader applies rclone's global Rx TokenBucket bandwidth limit cleanly to streaming downloads.
type bwLimitedReader struct {
	rc io.ReadCloser
}

func (b *bwLimitedReader) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		accounting.TokenBucket.LimitBandwidth(accounting.TokenBucketSlotTransportRx, n)
	}
	return n, err
}

func (b *bwLimitedReader) Close() error {
	return b.rc.Close()
}

// CopyFile uploads a single local file directly to destDir in-process, reporting live transferred bytes.
func (c *Client) CopyFile(ctx context.Context, srcPath, destDir string, onBytes func(totalBytes int64)) error {
	rctx, err := c.withContext(ctx)
	if err != nil {
		return err
	}
	const groupName = "relay-direct"
	rctx = accounting.WithStatsGroup(rctx, groupName)
	stats := accounting.StatsGroup(rctx, groupName)
	stats.ResetCounters()
	defer stats.ResetCounters()

	srcDir := filepath.Dir(srcPath)
	srcName := filepath.Base(srcPath)
	fsrc, err := rclonefs.NewFs(rctx, ":local:"+filepath.ToSlash(srcDir))
	if err != nil {
		return fmt.Errorf("打开本地源目录失败: %w", err)
	}
	fdst, err := rclonefs.NewFs(rctx, strings.TrimRight(destDir, "/"))
	if err != nil {
		return fmt.Errorf("打开远端目标目录失败: %w", err)
	}

	stopPoll := make(chan struct{})
	if onBytes != nil {
		go func() {
			tk := time.NewTicker(400 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stopPoll:
					return
				case <-rctx.Done():
					return
				case <-tk.C:
					onBytes(stats.GetBytes())
				}
			}
		}()
	}

	var copyErr error
	attempts := maxInt(1, c.Retries)
retryLoop:
	for i := 0; i < attempts; i++ {
		if rctx.Err() != nil {
			copyErr = rctx.Err()
			break
		}
		stats.ResetCounters()
		copyErr = operations.CopyFile(rctx, fdst, fsrc, srcName, srcName)
		if copyErr == nil {
			break
		}
		if rctx.Err() != nil {
			copyErr = rctx.Err()
			break
		}
		if i+1 < attempts {
			wait := time.Duration(minInt(10, i+1)) * time.Second
			select {
			case <-rctx.Done():
				copyErr = rctx.Err()
				break retryLoop
			case <-time.After(wait):
			}
		}
	}
	close(stopPoll)
	return copyErr
}

// VerifyFile verifies that a single uploaded local file matches its remote counterpart.
// mode == "quick": checks exact byte size only.
// mode == "full": performs full byte-for-byte streaming readback comparison (operations.CheckIdenticalDownload).
func (c *Client) VerifyFile(ctx context.Context, srcPath, destDir, mode string) error {
	if mode == "none" {
		return nil
	}
	rctx, err := c.withContext(ctx)
	if err != nil {
		return err
	}
	srcDir := filepath.Dir(srcPath)
	srcName := filepath.Base(srcPath)
	fsrc, err := rclonefs.NewFs(rctx, ":local:"+filepath.ToSlash(srcDir))
	if err != nil {
		return err
	}
	fdst, err := rclonefs.NewFs(rctx, strings.TrimRight(destDir, "/"))
	if err != nil {
		return err
	}
	srcObj, err := fsrc.NewObject(rctx, srcName)
	if err != nil {
		return fmt.Errorf("读取本地源文件对象失败: %w", err)
	}
	dstObj, err := fdst.NewObject(rctx, srcName)
	if err != nil {
		return fmt.Errorf("云端找不到已上传文件 (%s): %w", srcName, err)
	}
	if srcObj.Size() != dstObj.Size() {
		return fmt.Errorf("文件大小不一致（本地 %d / 云端 %d）", srcObj.Size(), dstObj.Size())
	}
	if mode == "quick" {
		return nil
	}
	equal, err := operations.CheckIdenticalDownload(rctx, srcObj, dstObj)
	if err != nil {
		return fmt.Errorf("回读比对出错: %w", err)
	}
	if !equal {
		return errors.New("云端回读内容与本地源文件不一致")
	}
	return nil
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
