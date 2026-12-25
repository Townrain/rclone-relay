package engine

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"strings"

	"rclone-relay/internal/config"
	"rclone-relay/internal/rclone"
)

// HashPair holds both MD5 (32-hex) and SHA-256 (64-hex) computed in a single streaming pass.
type HashPair struct {
	MD5    string
	SHA256 string
}

// StreamRemoteHashes streams a remote object directly into MD5 + SHA-256 with zero local temp disk.
func StreamRemoteHashes(ctx context.Context, client *rclone.Client, remoteFile string) (HashPair, error) {
	rc, err := client.OpenRemote(ctx, remoteFile)
	if err != nil {
		return HashPair{}, fmt.Errorf("打开云端回读流失败: %w", err)
	}
	defer rc.Close()

	hMD5 := md5.New()
	hSHA := sha256.New()
	buf := make([]byte, 1024*1024)
	mw := io.MultiWriter(hMD5, hSHA)
	if _, err := io.CopyBuffer(mw, rc, buf); err != nil {
		return HashPair{}, fmt.Errorf("回读流中断: %w", err)
	}
	return HashPair{
		MD5:    hex.EncodeToString(hMD5.Sum(nil)),
		SHA256: hex.EncodeToString(hSHA.Sum(nil)),
	}, nil
}

// StreamRemoteMD5 streams the remote object directly into MD5 in-process with zero local temp disk.
func StreamRemoteMD5(ctx context.Context, client *rclone.Client, remoteFile string) (string, error) {
	hp, err := StreamRemoteHashes(ctx, client, remoteFile)
	if err != nil {
		return "", err
	}
	return hp.MD5, nil
}

type sampleWindow struct {
	Offset int64
	Length int64
}

func buildSampleWindows(length int64) []sampleWindow {
	if length <= 0 {
		return nil
	}
	const fullCutoff = 4 * config.MiB
	if length <= fullCutoff {
		return []sampleWindow{{Offset: 0, Length: length}}
	}
	win := config.MiB
	if length/4 < win {
		win = length / 4
	}
	windows := []sampleWindow{
		{Offset: 0, Length: win},            // head
		{Offset: length - win, Length: win}, // tail
	}
	// Two crypto-random interior windows (first half & second half) to catch silent mid-file corruption
	mid := length / 2
	if mid-win > win {
		if rOff, ok := cryptoRandInt64(win, mid-win); ok {
			windows = append(windows, sampleWindow{Offset: rOff, Length: win})
		}
	}
	if length-2*win > mid {
		if rOff, ok := cryptoRandInt64(mid, length-2*win); ok {
			windows = append(windows, sampleWindow{Offset: rOff, Length: win})
		}
	}
	return windows
}

func cryptoRandInt64(minVal, maxExclusive int64) (int64, bool) {
	if maxExclusive <= minVal {
		return minVal, true
	}
	span := maxExclusive - minVal
	n, err := rand.Int(rand.Reader, big.NewInt(span))
	if err != nil {
		return minVal, false
	}
	return minVal + n.Int64(), true
}

// VerifyRemoteSliceSample checks exact remote byte length via StatRemote (bypassing directory caches)
// and compares Head + Tail + 2 random interior Range windows (up to 4 MiB total) byte-for-byte against
// local reader r (e.g. *os.File or parityReaderAt). Ideal for rate-limited consumer clouds.
func VerifyRemoteSliceSample(ctx context.Context, client *rclone.Client, localAt io.ReaderAt, baseOffset, length int64, remoteFile string) (int64, error) {
	remoteSz, err := client.StatRemote(ctx, remoteFile)
	if err != nil {
		return 0, fmt.Errorf("探测远端分片失败: %w", err)
	}
	if remoteSz != length {
		return 0, fmt.Errorf("远端分片大小不符（本地 %d / 云端 %d）", length, remoteSz)
	}
	if length == 0 {
		return 0, nil
	}
	windows := buildSampleWindows(length)
	var totalSampled int64
	for _, w := range windows {
		if err := ctx.Err(); err != nil {
			return totalSampled, err
		}
		localBuf := make([]byte, w.Length)
		sec := io.NewSectionReader(localAt, baseOffset+w.Offset, w.Length)
		if _, err := io.ReadFull(sec, localBuf); err != nil {
			return totalSampled, fmt.Errorf("读取本地抽检区间 [%d+%d] 失败: %w", w.Offset, w.Length, err)
		}
		remoteBuf, err := client.ReadRemoteRange(ctx, remoteFile, w.Offset, w.Length)
		if err != nil {
			if errors.Is(err, rclone.ErrRangeNotSupported) {
				return totalSampled, fmt.Errorf("远端不支持 Range 区间抽检（请将校验档位切换为 full 完整校验或 quick 快速探测）: %w", err)
			}
			return totalSampled, fmt.Errorf("远端抽检区间 [%d+%d] 回读失败: %w", w.Offset, w.Length, err)
		}
		if !bytes.Equal(localBuf, remoteBuf) {
			return totalSampled, fmt.Errorf("远端抽检区间 [%d+%d] 内容与本地不一致（疑似静默损坏或加密密钥不匹配）", w.Offset, w.Length)
		}
		totalSampled += w.Length
	}
	return totalSampled, nil
}

// VerifyRemoteFileSample runs Range sampling verification on a single local file.
func VerifyRemoteFileSample(ctx context.Context, client *rclone.Client, localPath, remoteFile string) (int64, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return VerifyRemoteSliceSample(ctx, client, f, 0, fi.Size(), remoteFile)
}

// VerifyExpectedHash validates an optional user-provided expected digest (auto-detecting 32-hex MD5 or 64-hex SHA-256).
func VerifyExpectedHash(expected, actualMD5, actualSHA256 string) error {
	exp := strings.ToLower(strings.TrimSpace(expected))
	if exp == "" {
		return nil
	}
	for i := 0; i < len(exp); i++ {
		c := exp[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return fmt.Errorf("期望校验值包含非法字符（应为 32 位 MD5 或 64 位 SHA-256）: %q", expected)
		}
	}
	switch len(exp) {
	case 32:
		if actualMD5 != exp {
			return fmt.Errorf("还原文件 MD5 不一致（实得 %s / 期望 %s），已拒绝覆盖目标文件", actualMD5, exp)
		}
		return nil
	case 64:
		if actualSHA256 != exp {
			return fmt.Errorf("还原文件 SHA-256 不一致（实得 %s / 期望 %s），已拒绝覆盖目标文件", actualSHA256, exp)
		}
		return nil
	default:
		return errors.New("期望校验值长度无效（应为 32 位十六进制 MD5 或 64 位十六进制 SHA-256）")
	}
}
