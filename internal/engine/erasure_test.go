package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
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

func TestCryptResumeCatchesSilentCorruptionAndUnverifiedManifest(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(func() { rclone.ActiveSession().LoadEmpty() })

	cipherDir := filepath.ToSlash(filepath.Join(tmp, "cipher"))
	_ = os.MkdirAll(cipherDir, 0o755)
	confPath := filepath.Join(tmp, "rclone.conf")
	obs := obscure.MustObscure("crypt-resume-secret")
	confBody := "[raw]\ntype = local\n\n[enc]\ntype = crypt\nremote = raw:" + cipherDir + "\npassword = " + obs + "\n"
	if err := os.WriteFile(confPath, []byte(confBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// 260 KiB file -> 4 slices of 64 KiB + 4 KiB
	srcPath := filepath.Join(tmp, "crypt_resume.bin")
	_ = makeNonPeriodicFile(t, srcPath, 260*1024, 5150)
	srcSHA := fileSHA256(t, srcPath)

	tf := config.DefaultProfile().Transfer
	tf.SliceMode = "always"
	tf.SliceSize = "64K"
	tf.HardMaxSlice = "0"
	tf.Resume = true
	tf.Retries = 1

	client, err := rclone.NewClient("", confPath, filepath.Join(tmp, "cache"), tf)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// 1. Initial upload with verify=none -> writes .relay.json with verified=false!
	tfNone := tf
	tfNone.VerifyMode = "none"
	if _, err := Upload(ctx, client, UploadRequest{
		TaskID:      "crypt-none-1",
		SourcePath:  srcPath,
		Destination: "enc:vault",
		Transfer:    tfNone,
		LogDir:      filepath.Join(tmp, "logs1"),
	}, nil); err != nil {
		t.Fatalf("initial verify=none upload failed: %v", err)
	}

	// 2. Plant same-size corrupted plaintext directly into slice 2 on crypt remote
	badSlice2 := make([]byte, 64*1024)
	for i := range badSlice2 {
		badSlice2[i] = 0xEE
	}
	if err := client.WriteRemoteBytes(ctx, "enc:vault/crypt_resume.part002of005.bin", badSlice2); err != nil {
		t.Fatalf("plant corrupt crypt slice failed: %v", err)
	}

	// 3. Cross-machine resume with verify=sample (fresh logDir) -> MUST catch bad slice 2 (never skip via unverified manifest!)
	tfSample := tf
	tfSample.VerifyMode = "sample"
	resSample, err := Upload(ctx, client, UploadRequest{
		TaskID:      "crypt-sample-resume",
		SourcePath:  srcPath,
		Destination: "enc:vault",
		Transfer:    tfSample,
		LogDir:      filepath.Join(tmp, "logs2"),
	}, nil)
	if err != nil {
		t.Fatalf("sample resume over crypt failed: %v", err)
	}
	if resSample.SkippedParts != 4 {
		t.Fatalf("expected 4 skipped and 1 re-uploaded (corrupt slice 2), got skipped=%d", resSample.SkippedParts)
	}

	// 4. Now do a clean full-verified upload, then silently corrupt slice 3 in place (exact same size),
	//    and re-run full-verified resume -> MUST STILL catch & re-upload slice 3!
	tfFull := tf
	tfFull.VerifyMode = "full"
	logDir3 := filepath.Join(tmp, "logs3")
	if _, err := Upload(ctx, client, UploadRequest{
		TaskID:      "crypt-full-clean",
		SourcePath:  srcPath,
		Destination: "enc:vault",
		Transfer:    tfFull,
		LogDir:      logDir3,
	}, nil); err != nil {
		t.Fatalf("clean full upload over crypt failed: %v", err)
	}
	if err := client.WriteRemoteBytes(ctx, "enc:vault/crypt_resume.part003of005.bin", badSlice2); err != nil {
		t.Fatal(err)
	}
	resFull, err := Upload(ctx, client, UploadRequest{
		TaskID:      "crypt-full-resume-after-corrupt",
		SourcePath:  srcPath,
		Destination: "enc:vault",
		Transfer:    tfFull,
		LogDir:      logDir3,
	}, nil)
	if err != nil {
		t.Fatalf("full resume over crypt after corruption failed: %v", err)
	}
	if resFull.SkippedParts != 4 {
		t.Fatalf("expected full resume over crypt to catch & re-upload corrupt slice 3 (skipped=4), got skipped=%d", resFull.SkippedParts)
	}

	// 5. Verify final restored file matches original SHA-256 bit-for-bit
	outPath := filepath.Join(tmp, "crypt_restored.bin")
	rs, err := Restore(ctx, client, RestoreRequest{
		TaskID:      "crypt-restore-final",
		RemoteDir:   "enc:vault",
		BaseName:    "crypt_resume.bin",
		OutputPath:  outPath,
		ExpectedMD5: srcSHA,
	}, nil)
	if err != nil || rs.SHA256 != srcSHA {
		t.Fatalf("final crypt restore failed: err=%v rs=%+v", err, rs)
	}
}

func TestParityConflictsAllDataLostAndBoundedRangeSelfHeal(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(func() { rclone.ActiveSession().LoadEmpty() })

	emptyConf := filepath.Join(tmp, "rclone.conf")
	_ = os.WriteFile(emptyConf, []byte(""), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// === Subtest A: K=2, P=2 -> delete ALL data slices (100% data lost) + parity scheme conflict + stale parity file ===
	dirA := filepath.Join(tmp, "remoteA")
	_ = os.MkdirAll(dirA, 0o755)
	refA := ":local:" + filepath.ToSlash(dirA)

	srcA := filepath.Join(tmp, "all_lost.bin")
	_ = makeNonPeriodicFile(t, srcA, 150*1024+19, 31415)
	shaA := fileSHA256(t, srcA)

	tfA := config.DefaultProfile().Transfer
	tfA.SliceMode = "always"
	tfA.SliceSize = "100K"
	tfA.HardMaxSlice = "0"
	tfA.ParityShards = 2
	tfA.VerifyMode = "sample"
	tfA.Retries = 1

	clientA, err := rclone.NewClient("", emptyConf, filepath.Join(tmp, "cacheA"), tfA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Upload(ctx, clientA, UploadRequest{
		TaskID: "a-up", SourcePath: srcA, Destination: refA, Transfer: tfA, LogDir: filepath.Join(tmp, "logsA"),
	}, nil); err != nil {
		t.Fatalf("upload A failed: %v", err)
	}

	// Changing parity_shards (2 -> 1) in same remote dir MUST be blocked!
	tfConflict := tfA
	tfConflict.ParityShards = 1
	if _, err := Upload(ctx, clientA, UploadRequest{
		TaskID: "a-conflict", SourcePath: srcA, Destination: refA, Transfer: tfConflict, LogDir: filepath.Join(tmp, "logsA"),
	}, nil); err == nil {
		t.Fatalf("expected Upload to reject conflicting parity_shards scheme in same remote dir")
	}

	// Delete BOTH data slices (100% data lost, 2 parity shards survive == K=2!)
	_ = os.Remove(filepath.Join(dirA, "all_lost.part001of002.bin"))
	_ = os.Remove(filepath.Join(dirA, "all_lost.part002of002.bin"))

	groupsA, err := ListSliceGroups(ctx, clientA, refA)
	if err != nil || len(groupsA) != 1 {
		t.Fatalf("ListSliceGroups all-lost failed: err=%v groups=%+v", err, groupsA)
	}
	if groupsA[0].ExpectedCount != 2 || !groupsA[0].HealPossible || len(groupsA[0].MissingParts) != 2 {
		t.Fatalf("expected ExpectedCount=2 & HealPossible=true when all data lost with P=2, got: %+v", groupsA[0])
	}

	// Even if a stale parity001of003.rs exists (lexicographically after of002!), Restore matches by exact Name and heals!
	_ = os.WriteFile(filepath.Join(dirA, "all_lost.bin.parity001of003.rs"), make([]byte, 100*1024), 0o600)
	outA := filepath.Join(tmp, "healed_all_lost.bin")
	rsA, err := Restore(ctx, clientA, RestoreRequest{
		TaskID: "a-heal", RemoteDir: refA, BaseName: "all_lost.bin", OutputPath: outA, ExpectedMD5: shaA,
	}, nil)
	if err != nil || !rsA.Healed || rsA.SHA256 != shaA || fileSHA256(t, outA) != shaA {
		t.Fatalf("all-data-lost self-heal failed: err=%v rs=%+v", err, rsA)
	}

	// === Subtest B: K=6, P=2 with client.Transfers=2 -> exercises bounded-concurrency Range heal AND Path-B local reuse ===
	dirB := filepath.Join(tmp, "remoteB")
	_ = os.MkdirAll(dirB, 0o755)
	refB := ":local:" + filepath.ToSlash(dirB)

	// 1.9 MiB with 350 KiB slices => K=6 (> Transfers=2), exercises multi-stripe (> 256 KiB) bounded Range reconstruction!
	srcB := filepath.Join(tmp, "bounded_heal.tar")
	_ = makeNonPeriodicFile(t, srcB, 1900*1024+73, 271828)
	shaB := fileSHA256(t, srcB)

	tfB := config.DefaultProfile().Transfer
	tfB.SliceMode = "always"
	tfB.SliceSize = "350K"
	tfB.HardMaxSlice = "0"
	tfB.ParityShards = 2
	tfB.Transfers = 2
	tfB.VerifyMode = "sample"
	tfB.Retries = 1

	clientB, err := rclone.NewClient("", emptyConf, filepath.Join(tmp, "cacheB"), tfB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Upload(ctx, clientB, UploadRequest{
		TaskID: "b-up", SourcePath: srcB, Destination: refB, Transfer: tfB, LogDir: filepath.Join(tmp, "logsB"),
	}, nil); err != nil {
		t.Fatalf("upload B failed: %v", err)
	}

	// Case B1: Delete slices 2 & 5 -> upfront Path A bounded-concurrency Range heal (6 remote shards, maxConc=2)
	p2 := filepath.Join(dirB, "bounded_heal.part002of006.tar")
	p5 := filepath.Join(dirB, "bounded_heal.part005of006.tar")
	origP2, _ := os.ReadFile(p2)
	origP5, _ := os.ReadFile(p5)
	_ = os.Remove(p2)
	_ = os.Remove(p5)

	outB1 := filepath.Join(tmp, "healed_bounded_range.tar")
	rsB1, err := Restore(ctx, clientB, RestoreRequest{
		TaskID: "b-heal-range", RemoteDir: refB, BaseName: "bounded_heal.tar", OutputPath: outB1, ExpectedMD5: shaB,
	}, nil)
	if err != nil || !rsB1.Healed || fileSHA256(t, outB1) != shaB {
		t.Fatalf("bounded-concurrency Range heal failed: err=%v rs=%+v", err, rsB1)
	}

	// Case B2: Restore slices 2 & 5, then corrupt LAST slice 6 in place -> Path B downloads slices 1..5 locally,
	// hits corruption on slice 6, and RS self-heal reuses slices 1..5 from local outFile!
	_ = os.WriteFile(p2, origP2, 0o600)
	_ = os.WriteFile(p5, origP5, 0o600)
	p6 := filepath.Join(dirB, "bounded_heal.part006of006.tar")
	origP6, _ := os.ReadFile(p6)
	badP6 := append([]byte(nil), origP6...)
	badP6[len(badP6)/2] ^= 0xFF
	_ = os.WriteFile(p6, badP6, 0o600)

	outB2 := filepath.Join(tmp, "healed_local_reuse.tar")
	rsB2, err := Restore(ctx, clientB, RestoreRequest{
		TaskID: "b-heal-reuse", RemoteDir: refB, BaseName: "bounded_heal.tar", OutputPath: outB2, ExpectedMD5: shaB,
	}, nil)
	if err != nil || !rsB2.Healed || fileSHA256(t, outB2) != shaB {
		t.Fatalf("Path-B local-reuse self-heal failed: err=%v rs=%+v", err, rsB2)
	}
}

func TestParityReaderCacheConsistencyAndSafetyGates(t *testing.T) {
	tmp := t.TempDir()
	srcPath := filepath.Join(tmp, "cache_check.bin")
	_ = makeNonPeriodicFile(t, srcPath, 1100*1024+55, 7788)

	tf := config.DefaultProfile().Transfer
	tf.SliceMode = "always"
	tf.SliceSize = "400K"
	tf.HardMaxSlice = "0"
	tf.ParityShards = 2

	plan, err := BuildSlicePlan(srcPath, 1100*1024+55, tf)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	// Compare parity output read in tiny 13 KiB chunks (heavy stripe cache hits) vs full-slice read vs random jumps
	rSmall, err := newParityShardReaderAt(f, plan, 1)
	if err != nil {
		t.Fatal(err)
	}
	rBig, err := newParityShardReaderAt(f, plan, 1)
	if err != nil {
		t.Fatal(err)
	}
	shardLen := plan.ParityParts[1].Length
	full := make([]byte, shardLen)
	if _, err := rBig.ReadAt(full, 0); err != nil {
		t.Fatalf("full ReadAt failed: %v", err)
	}
	smallOut := make([]byte, shardLen)
	for off := int64(0); off < shardLen; {
		step := int64(13 * 1024)
		if shardLen-off < step {
			step = shardLen - off
		}
		n, rErr := rSmall.ReadAt(smallOut[off:off+step], off)
		if rErr != nil && rErr != io.EOF {
			t.Fatalf("small ReadAt failed at %d: %v", off, rErr)
		}
		if int64(n) != step {
			t.Fatalf("short read at %d: got %d want %d", off, n, step)
		}
		off += step
	}
	if string(full) != string(smallOut) {
		t.Fatalf("cached small ReadAt output diverged from full ReadAt output")
	}
	// Random tail jump check
	tailBuf := make([]byte, 32*1024)
	tailOff := shardLen - int64(len(tailBuf))
	if _, err := rSmall.ReadAt(tailBuf, tailOff); err != nil {
		t.Fatalf("random tail ReadAt failed: %v", err)
	}
	if string(tailBuf) != string(full[tailOff:]) {
		t.Fatalf("random tail ReadAt diverged from full parity shard")
	}

	// Manifest validation rejects malformed sizes
	badM := &RemoteManifest{
		FileName: "a.bin", TotalBytes: 100, ShardSize: 50, DataShards: 2, ParityShards: 0,
		DataSlices: []ManifestShard{{Index: 1, Name: "p1", Bytes: 50}, {Index: 2, Name: "p2", Bytes: 60}},
	}
	if err := validateRemoteManifest(badM, "a.bin"); err == nil {
		t.Fatalf("expected validateRemoteManifest to reject shard size > ShardSize")
	}

	// Upload rejects DeleteLocal=true + VerifyMode="none" without deleting source file
	emptyConf := filepath.Join(tmp, "rclone.conf")
	_ = os.WriteFile(emptyConf, []byte(""), 0o600)
	tfUnsafe := config.DefaultProfile().Transfer
	tfUnsafe.DeleteLocal = true
	tfUnsafe.VerifyMode = "none"
	client, err := rclone.NewClient("", emptyConf, filepath.Join(tmp, "cache"), tfUnsafe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Upload(context.Background(), client, UploadRequest{
		TaskID: "unsafe-del", SourcePath: srcPath, Destination: ":local:" + filepath.ToSlash(tmp), Transfer: tfUnsafe,
	}, nil); err == nil {
		t.Fatalf("expected Upload to reject DeleteLocal=true with VerifyMode=none")
	}
	if _, err := os.Stat(srcPath); err != nil {
		t.Fatalf("source file must remain intact when rejected")
	}
}
