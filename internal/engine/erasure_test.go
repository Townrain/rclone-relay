package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rclone/rclone/fs/config/obscure"
	"rclone-relay/internal/config"
	"rclone-relay/internal/rclone"
)

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestVerifyExpectedHashAutoDetect(t *testing.T) {
	md5Hex := "0123456789abcdef0123456789abcdef"
	shaHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	if err := VerifyExpectedHash("", md5Hex, shaHex); err != nil {
		t.Fatalf("empty expected should pass: %v", err)
	}
	if err := VerifyExpectedHash(md5Hex, md5Hex, shaHex); err != nil {
		t.Fatalf("matching 32-hex MD5 should pass: %v", err)
	}
	if err := VerifyExpectedHash(shaHex, md5Hex, shaHex); err != nil {
		t.Fatalf("matching 64-hex SHA-256 should pass: %v", err)
	}
	if err := VerifyExpectedHash("ffffffffffffffffffffffffffffffff", md5Hex, shaHex); err == nil {
		t.Fatalf("mismatched MD5 should fail")
	}
	if err := VerifyExpectedHash("ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", md5Hex, shaHex); err == nil {
		t.Fatalf("mismatched SHA-256 should fail")
	}
	if err := VerifyExpectedHash("not-a-valid-hash", md5Hex, shaHex); err == nil {
		t.Fatalf("malformed hash should fail")
	}
}

func TestRangeSampleVerifyOverCryptAndCorruptionCatch(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(func() { rclone.ActiveSession().LoadEmpty() })

	// Set up real embedded crypt -> local backend
	cipherDir := filepath.ToSlash(filepath.Join(tmp, "cipher"))
	_ = os.MkdirAll(cipherDir, 0o755)
	confPath := filepath.Join(tmp, "rclone.conf")
	obs := obscure.MustObscure("sample-verify-secret")
	confBody := "[raw]\ntype = local\n\n[enc]\ntype = crypt\nremote = raw:" + cipherDir + "\npassword = " + obs + "\n"
	if err := os.WriteFile(confPath, []byte(confBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// 6 MiB non-periodic file (> 4 MiB cutoff => exercises 4 separate 1 MiB HTTP Range windows through crypt!)
	srcPath := filepath.Join(tmp, "large_sample.bin")
	srcMD5 := makeNonPeriodicFile(t, srcPath, 6*1024*1024+77, 4242)
	srcSHA := fileSHA256(t, srcPath)

	tf := config.DefaultProfile().Transfer
	tf.SliceMode = "never"
	tf.VerifyMode = "sample"
	tf.Retries = 1

	client, err := rclone.NewClient("", confPath, filepath.Join(tmp, "cache"), tf)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	res, err := Upload(ctx, client, UploadRequest{
		TaskID:      "sample-crypt-direct",
		SourcePath:  srcPath,
		Destination: "enc:vault",
		Transfer:    tf,
		LogDir:      filepath.Join(tmp, "logs"),
	}, nil)
	if err != nil {
		t.Fatalf("direct sample verify over crypt failed: %v", err)
	}
	if res.MD5 != srcMD5 || res.SHA256 != srcSHA {
		t.Fatalf("hash mismatch: md5=%s sha=%s", res.MD5, res.SHA256)
	}

	// Now verify sample mode catches 1-byte corruption at head AND tail on :local:
	plainDir := filepath.Join(tmp, "plain_remote")
	_ = os.MkdirAll(plainDir, 0o755)
	plainFile := filepath.Join(plainDir, "large_sample.bin")
	origBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(plainFile, origBytes, 0o600)
	remoteRef := ":local:" + filepath.ToSlash(plainFile)

	// Clean match succeeds and samples 4 MiB (< 6 MiB total)
	sampled, err := VerifyRemoteFileSample(ctx, client, srcPath, remoteRef)
	if err != nil {
		t.Fatalf("clean sample verify failed: %v", err)
	}
	if sampled != 4*config.MiB {
		t.Fatalf("expected 4 MiB sampled on 6 MiB file, got %d", sampled)
	}

	// Flip 1 byte at tail -> MUST fail!
	corruptTail := append([]byte(nil), origBytes...)
	corruptTail[len(corruptTail)-1] ^= 0xFF
	_ = os.WriteFile(plainFile, corruptTail, 0o600)
	if _, err := VerifyRemoteFileSample(ctx, client, srcPath, remoteRef); err == nil {
		t.Fatalf("expected sample verify to catch 1-byte tail corruption")
	}

	// Flip 1 byte at head -> MUST fail!
	corruptHead := append([]byte(nil), origBytes...)
	corruptHead[0] ^= 0xFF
	_ = os.WriteFile(plainFile, corruptHead, 0o600)
	if _, err := VerifyRemoteFileSample(ctx, client, srcPath, remoteRef); err == nil {
		t.Fatalf("expected sample verify to catch 1-byte head corruption")
	}
}

func TestSystematicReedSolomonErasureCodingAndSelfHealing(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(func() { rclone.ActiveSession().LoadEmpty() })

	emptyConf := filepath.Join(tmp, "rclone.conf")
	_ = os.WriteFile(emptyConf, []byte(""), 0o600)
	remoteDir := filepath.Join(tmp, "remote", "rs_vault")
	_ = os.MkdirAll(remoteDir, 0o755)
	remoteRef := ":local:" + filepath.ToSlash(remoteDir)
	logDir := filepath.Join(tmp, "logs")

	// Odd unaligned size: 700 KiB + 137 bytes -> with 200 KiB slices => K=4 (200K, 200K, 200K, 100K+137B), P=2
	srcPath := filepath.Join(tmp, "disk_image.tar")
	srcMD5 := makeNonPeriodicFile(t, srcPath, 700*1024+137, 8888)
	srcSHA := fileSHA256(t, srcPath)

	tf := config.DefaultProfile().Transfer
	tf.SliceMode = "always"
	tf.SliceSize = "200K"
	tf.HardMaxSlice = "0"
	tf.ParityShards = 2
	tf.VerifyMode = "sample"
	tf.Resume = true
	tf.Retries = 1

	client, err := rclone.NewClient("", emptyConf, filepath.Join(tmp, "cache"), tf)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// 1. Upload with K=4 data slices + P=2 RS parity shards + remote .relay.json manifest
	res, err := Upload(ctx, client, UploadRequest{
		TaskID:      "rs-up-1",
		SourcePath:  srcPath,
		Destination: remoteRef,
		Transfer:    tf,
		LogDir:      logDir,
	}, nil)
	if err != nil {
		t.Fatalf("RS upload failed: %v", err)
	}
	if res.PartCount != 4 || res.ParityCount != 2 || res.MD5 != srcMD5 || res.SHA256 != srcSHA {
		t.Fatalf("unexpected RS upload result: %+v", res)
	}

	// 2. Verify ZERO FORMAT LOCK-IN: plain raw concatenation of the 4 data slices equals original file!
	var concat []byte
	for _, name := range []string{
		"disk_image.part001of004.tar",
		"disk_image.part002of004.tar",
		"disk_image.part003of004.tar",
		"disk_image.part004of004.tar",
	} {
		b, err := os.ReadFile(filepath.Join(remoteDir, name))
		if err != nil {
			t.Fatalf("missing data slice %s: %v", name, err)
		}
		concat = append(concat, b...)
	}
	concatSHA := sha256.Sum256(concat)
	if hex.EncodeToString(concatSHA[:]) != srcSHA {
		t.Fatalf("zero-lock-in raw concat mismatch: data slices must stay untouched!")
	}

	// 3. Cross-machine resume: wipe local logs/ completely, re-run Upload -> skips all 4 data + 2 parity via remote .relay.json!
	_ = os.RemoveAll(logDir)
	resResume, err := Upload(ctx, client, UploadRequest{
		TaskID:      "rs-up-cross-host-resume",
		SourcePath:  srcPath,
		Destination: remoteRef,
		Transfer:    tf,
		LogDir:      logDir,
	}, nil)
	if err != nil {
		t.Fatalf("cross-host RS resume failed: %v", err)
	}
	if resResume.SkippedParts != 6 || resResume.SHA256 != srcSHA {
		t.Fatalf("expected 6 skipped shards (4 data + 2 parity), got %d", resResume.SkippedParts)
	}

	// Backup intact slice bytes for subsequent fault injection tests
	part1Path := filepath.Join(remoteDir, "disk_image.part001of004.tar")
	part2Path := filepath.Join(remoteDir, "disk_image.part002of004.tar")
	part3Path := filepath.Join(remoteDir, "disk_image.part003of004.tar")
	part4Path := filepath.Join(remoteDir, "disk_image.part004of004.tar")
	parity1Path := filepath.Join(remoteDir, "disk_image.tar.parity001of002.rs")
	origPart1, _ := os.ReadFile(part1Path)
	origPart2, _ := os.ReadFile(part2Path)
	origPart4, _ := os.ReadFile(part4Path)
	origParity1, _ := os.ReadFile(parity1Path)

	// 4. Self-heal Case A: Delete BOTH middle slice 2 AND tail slice 4 (unaligned last slice!) -> 2 lost == P=2!
	_ = os.Remove(part2Path)
	_ = os.Remove(part4Path)

	groups, err := ListSliceGroups(ctx, client, remoteRef)
	if err != nil || len(groups) != 1 {
		t.Fatalf("ListSliceGroups failed: err=%v groups=%+v", err, groups)
	}
	if groups[0].Complete || !groups[0].HealPossible || groups[0].ParityCount != 2 {
		t.Fatalf("expected HealPossible=true with 2 parity shards, got: %+v", groups[0])
	}

	healedOut1 := filepath.Join(tmp, "healed_missing_2_4.tar")
	rs1, err := Restore(ctx, client, RestoreRequest{
		TaskID:      "rs-heal-missing",
		RemoteDir:   remoteRef,
		BaseName:    "disk_image.tar",
		OutputPath:  healedOut1,
		ExpectedMD5: srcSHA, // 64-hex SHA-256 auto-detection!
	}, nil)
	if err != nil {
		t.Fatalf("RS self-heal (missing slices 2 & 4) failed: %v", err)
	}
	if !rs1.Healed || rs1.SHA256 != srcSHA || fileSHA256(t, healedOut1) != srcSHA {
		t.Fatalf("healed file mismatch: rs=%+v", rs1)
	}

	// 5. Self-heal Case B: Restore files, then SILENTLY CORRUPT BOTH data slice 1 AND parity slice 1 in place (exact same byte lengths!)
	_ = os.WriteFile(part2Path, origPart2, 0o600)
	_ = os.WriteFile(part4Path, origPart4, 0o600)
	badPart1 := append([]byte(nil), origPart1...)
	badPart1[12345] ^= 0x5A
	badParity1 := append([]byte(nil), origParity1...)
	badParity1[54321] ^= 0xA5
	_ = os.WriteFile(part1Path, badPart1, 0o600)
	_ = os.WriteFile(parity1Path, badParity1, 0o600)

	healedOut2 := filepath.Join(tmp, "healed_corrupt_in_place.tar")
	rs2, err := Restore(ctx, client, RestoreRequest{
		TaskID:     "rs-heal-corrupt",
		RemoteDir:  remoteRef,
		BaseName:   "disk_image.tar",
		OutputPath: healedOut2,
	}, nil)
	if err != nil {
		t.Fatalf("RS self-heal (silent corrupt data1 + corrupt parity1) failed: %v", err)
	}
	if !rs2.Healed || rs2.SHA256 != srcSHA || fileSHA256(t, healedOut2) != srcSHA {
		t.Fatalf("in-place corruption self-heal mismatch: rs=%+v", rs2)
	}

	// 6. Self-heal Case C: Lose 3 data slices (> P=2) -> MUST fail cleanly without writing corrupt file!
	_ = os.Remove(part1Path)
	_ = os.Remove(part2Path)
	_ = os.Remove(part3Path)
	failOut := filepath.Join(tmp, "should_fail_3_missing.tar")
	if _, err := Restore(ctx, client, RestoreRequest{
		TaskID:     "rs-heal-too-many-lost",
		RemoteDir:  remoteRef,
		BaseName:   "disk_image.tar",
		OutputPath: failOut,
	}, nil); err == nil {
		t.Fatalf("expected Restore to fail when 3 slices lost with only P=2 parity")
	}
	if _, err := os.Stat(failOut); err == nil {
		t.Fatalf("unhealable restore must not leave an output file")
	}
}
