package engine

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/rclone/rclone/fs/config/obscure"
	"rclone-relay/internal/config"
	"rclone-relay/internal/rclone"
)

func TestBuildSlicePlanDynamicParameters(t *testing.T) {
	// Boundary test: exact threshold => direct; threshold+1 => sliced
	tf := config.TransferConfig{
		SliceMode:      "auto",
		SliceThreshold: "8G",
		SliceSize:      "3.5G",
		HardMaxSlice:   "8G",
	}
	p1, err := BuildSlicePlan("archive.img", 8*config.GiB, tf)
	if err != nil {
		t.Fatal(err)
	}
	if p1.UseSlice || p1.PartCount != 1 {
		t.Fatalf("exact threshold should stay direct: %+v", p1)
	}

	p2, err := BuildSlicePlan("archive.img", 8*config.GiB+1, tf)
	if err != nil {
		t.Fatal(err)
	}
	if !p2.UseSlice || p2.PartCount != 3 {
		t.Fatalf("expected 3 slices at 3.5G each for 8G+1, got %+v", p2)
	}
	if p2.Parts[0].Name != "archive.part001of003.img" || p2.Parts[2].Name != "archive.part003of003.img" || p2.Parts[2].Offset+p2.Parts[2].Length != p2.TotalBytes {
		t.Fatalf("slice names/offsets mismatch: %+v", p2.Parts)
	}

	// User chooses arbitrary smaller slice size with hard cap disabled
	tfCustom := config.TransferConfig{
		SliceMode:    "always",
		SliceSize:    "250M",
		HardMaxSlice: "0",
	}
	p3, err := BuildSlicePlan("archive.tar", 600*config.MiB, tfCustom)
	if err != nil {
		t.Fatal(err)
	}
	if !p3.UseSlice || p3.PartCount != 3 {
		t.Fatalf("expected 3 parts for 600M / 250M, got %+v", p3)
	}

	// Hard cap enforced
	tfBad := config.TransferConfig{
		SliceMode:    "always",
		SliceSize:    "9G",
		HardMaxSlice: "8G",
	}
	if _, err := BuildSlicePlan("big.bin", 20*config.GiB, tfBad); err == nil {
		t.Fatalf("expected hard max violation error")
	}
}

func TestCheckSafeToDeleteAndSingleFileGate(t *testing.T) {
	tmp := t.TempDir()
	protected := filepath.Join(tmp, "app")
	_ = os.MkdirAll(protected, 0o755)
	normalFile := filepath.Join(tmp, "payload.img")
	_ = os.WriteFile(normalFile, []byte("ok"), 0o600)
	normalDir := filepath.Join(tmp, "normal_dir")
	_ = os.MkdirAll(normalDir, 0o755)

	refuseCases := []string{
		"",
		`\\server\share\file`,
		protected,
		filepath.Join(protected, "rclone.conf"),
		tmp, // parent of protected app dir
	}
	if runtime.GOOS == "windows" {
		refuseCases = append(refuseCases, `C:\`, `C:\Windows`, `C:\Windows\Temp`)
	} else {
		refuseCases = append(refuseCases, "/", "/etc", "/usr")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		refuseCases = append(refuseCases, home)
	}
	for _, p := range refuseCases {
		if err := CheckSafeToDelete(p, protected); err == nil {
			t.Errorf("expected CheckSafeToDelete(%q) to refuse", p)
		}
	}
	if err := CheckSafeToDelete(normalFile, protected); err != nil {
		t.Errorf("expected normal file to be allowed, got: %v", err)
	}
	// RemoveLocalGated must NEVER recursively delete a directory
	if err := RemoveLocalGated(normalDir, protected); err == nil {
		t.Errorf("expected RemoveLocalGated to refuse directory deletion")
	}
	if _, err := os.Stat(normalDir); err != nil {
		t.Errorf("directory should still exist after refused RemoveLocalGated")
	}
}

func TestCheckSourceAllowedForUpload(t *testing.T) {
	base := t.TempDir()
	_ = os.MkdirAll(filepath.Join(base, "config"), 0o755)
	_ = os.MkdirAll(filepath.Join(base, "profiles"), 0o755)

	backupNextToExe := filepath.Join(base, "disk_backup.img")
	_ = os.WriteFile(backupNextToExe, []byte("payload"), 0o600)
	confNextToExe := filepath.Join(base, "rclone.conf")
	_ = os.WriteFile(confNextToExe, []byte("[s3]\ntype = s3\n"), 0o600)
	insideConfig := filepath.Join(base, "config", "secret.txt")
	_ = os.WriteFile(insideConfig, []byte("secret"), 0o600)

	if err := checkSourceAllowedForUpload(backupNextToExe, []string{base}); err != nil {
		t.Fatalf("expected normal backup next to standalone exe to be allowed, got: %v", err)
	}
	if err := checkSourceAllowedForUpload(confNextToExe, []string{base}); err == nil {
		t.Fatalf("expected rclone.conf inside baseDir to be rejected")
	}
	if err := checkSourceAllowedForUpload(insideConfig, []string{base}); err == nil {
		t.Fatalf("expected file inside config/ subdir to be rejected")
	}
}

func TestSpeedTrackerRollbackOnRetry(t *testing.T) {
	tr := NewSpeedTracker(1000, 20)
	tr.AddBytes(600)
	done, pct, _, _, _ := tr.Sample()
	if done != 600 || pct < 59.9 || pct > 60.1 {
		t.Fatalf("expected 600 / 60%%, got %d / %.1f%%", done, pct)
	}
	// Roll back 600 bytes on slice retry -> must return to 0, NOT stay at 600
	tr.SubBytes(600)
	done, pct, _, _, _ = tr.Sample()
	if done != 0 || pct != 0 {
		t.Fatalf("expected rollback to 0 / 0%%, got %d / %.1f%%", done, pct)
	}
	// Retry succeeds with 600 bytes -> must report 60%, NOT 100%
	tr.AddBytes(600)
	done, pct, _, _, _ = tr.Sample()
	if done != 600 || pct < 59.9 || pct > 60.1 {
		t.Fatalf("expected 600 / 60%% after retry, got %d / %.1f%%", done, pct)
	}
}

func makeNonPeriodicFile(t *testing.T, path string, length int, seed uint64) string {
	t.Helper()
	buf := make([]byte, length)
	var block [8]byte
	for off := 0; off < length; off += 32 {
		binary.LittleEndian.PutUint64(block[:], seed+uint64(off))
		sum := sha256.Sum256(block[:])
		copy(buf[off:], sum[:])
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	h := md5.Sum(buf)
	return hex.EncodeToString(h[:])
}

func fileMD5(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h := md5.Sum(b)
	return hex.EncodeToString(h[:])
}

func TestRealRcloneUploadPartialResumeVerifyAndRestore(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(func() {
		rclone.ActiveSession().LoadEmpty()
	})
	emptyConf := filepath.Join(tmp, "rclone.conf")
	_ = os.WriteFile(emptyConf, []byte(""), 0o600)
	remoteRoot := filepath.Join(tmp, "remote")
	_ = os.MkdirAll(filepath.Join(remoteRoot, "vault"), 0o755)
	remoteRef := ":local:" + filepath.ToSlash(filepath.Join(remoteRoot, "vault"))
	logDir := filepath.Join(tmp, "logs")

	tf := config.DefaultProfile().Transfer
	tf.BandwidthLimit = "100M"
	tf.SliceMode = "always"
	tf.SliceSize = "64K"
	tf.HardMaxSlice = "0"
	tf.Resume = true
	tf.VerifyMode = "full"

	client, err := rclone.NewClient("", emptyConf, filepath.Join(tmp, "cache"), tf)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Streaming split upload on 200KB non-periodic data (4 slices: 64K x 3 + 8K)
	srcPath := filepath.Join(tmp, "sample_img.bin")
	srcMD5 := makeNonPeriodicFile(t, srcPath, 200*1024, 2026)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	res, err := Upload(ctx, client, UploadRequest{
		TaskID:      "e2e-slice-1",
		SourcePath:  srcPath,
		Destination: remoteRef,
		Transfer:    tf,
		LogDir:      logDir,
	}, nil)
	if err != nil {
		t.Fatalf("initial sliced upload failed: %v", err)
	}
	if res.Mode != "slice" || res.PartCount != 4 || res.SkippedParts != 0 {
		t.Fatalf("unexpected upload result: %+v", res)
	}
	if res.MD5 != srcMD5 {
		t.Fatalf("expected UploadResult.MD5=%s, got %s", srcMD5, res.MD5)
	}
	if res.ReceiptPath == "" {
		t.Fatalf("expected local receipt to be written")
	}
	// Verify receipt JSON persists full FileMD5 accurately
	rcptBytes, err := os.ReadFile(res.ReceiptPath)
	if err != nil {
		t.Fatal(err)
	}
	var rcpt UploadReceipt
	if err := json.Unmarshal(rcptBytes, &rcpt); err != nil {
		t.Fatal(err)
	}
	if rcpt.FileMD5 != srcMD5 {
		t.Fatalf("expected receipt file_md5=%s, got %q", srcMD5, rcpt.FileMD5)
	}

	// 2. Hash-verified partial resume:
	//    - remove part 2
	//    - truncate part 3
	//    - corrupt part 4 keeping the EXACT same byte length (8KB)!
	//    Only part 1 should be skipped; parts 2, 3, AND corrupted same-size part 4 MUST be re-uploaded!
	part2 := filepath.Join(remoteRoot, "vault", "sample_img.part002of004.bin")
	part3 := filepath.Join(remoteRoot, "vault", "sample_img.part003of004.bin")
	part4 := filepath.Join(remoteRoot, "vault", "sample_img.part004of004.bin")
	if err := os.Remove(part2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part3, []byte("truncated"), 0o600); err != nil {
		t.Fatal(err)
	}
	makeNonPeriodicFile(t, part4, 8*1024, 999999) // exact same size, corrupt content!

	res2, err := Upload(ctx, client, UploadRequest{
		TaskID:      "e2e-slice-resume",
		SourcePath:  srcPath,
		Destination: remoteRef,
		Transfer:    tf,
		LogDir:      logDir,
	}, nil)
	if err != nil {
		t.Fatalf("partial resume upload failed: %v", err)
	}
	if res2.SkippedParts != 1 {
		t.Fatalf("expected only 1 skipped slice (part001), corrupted same-size part004 must re-upload; got skipped=%d", res2.SkippedParts)
	}
	if res2.MD5 != srcMD5 {
		t.Fatalf("resumed upload whole-file MD5 mismatch: got=%s want=%s", res2.MD5, srcMD5)
	}

	// 3. ListSliceGroups + zero-temp streaming Restore with ExpectedMD5 check
	groups, err := ListSliceGroups(ctx, client, remoteRef)
	if err != nil {
		t.Fatalf("ListSliceGroups failed: %v", err)
	}
	if len(groups) != 1 || !groups[0].Complete || groups[0].Count != 4 || groups[0].ExpectedCount != 4 {
		t.Fatalf("unexpected slice groups: %+v", groups)
	}

	restoredOut := filepath.Join(tmp, "restored.bin")
	rsRes, err := Restore(ctx, client, RestoreRequest{
		TaskID:      "e2e-restore",
		RemoteDir:   remoteRef,
		BaseName:    "sample_img.bin",
		OutputPath:  restoredOut,
		ExpectedMD5: srcMD5,
	}, nil)
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if rsRes.MD5 != srcMD5 || fileMD5(t, restoredOut) != srcMD5 {
		t.Fatalf("restored MD5 mismatch: got=%s want=%s", rsRes.MD5, srcMD5)
	}

	// 4. Wrong ExpectedMD5 must fail AND preserve existing restoredOut intact
	if _, err := Restore(ctx, client, RestoreRequest{
		TaskID:      "e2e-restore-badmd5",
		RemoteDir:   remoteRef,
		BaseName:    "sample_img",
		OutputPath:  restoredOut,
		ExpectedMD5: "00000000000000000000000000000000",
	}, nil); err == nil {
		t.Fatalf("expected Restore to fail on wrong ExpectedMD5")
	}
	if fileMD5(t, restoredOut) != srcMD5 {
		t.Fatalf("failed restore clobbered existing output file")
	}

	// 5. Tail truncation check: remove the LAST slice (part004of004) -> MUST be caught!
	if err := os.Remove(part4); err != nil {
		t.Fatal(err)
	}
	tailGroups, err := ListSliceGroups(ctx, client, remoteRef)
	if err != nil {
		t.Fatal(err)
	}
	if len(tailGroups) != 1 || tailGroups[0].Complete || len(tailGroups[0].MissingParts) != 1 || tailGroups[0].MissingParts[0] != 4 {
		t.Fatalf("expected tail truncation to report missing part [4], got: %+v", tailGroups)
	}
	tailOut := filepath.Join(tmp, "should_not_exist_tail.bin")
	if _, err := Restore(ctx, client, RestoreRequest{
		TaskID:     "e2e-restore-tail-gap",
		RemoteDir:  remoteRef,
		BaseName:   "sample_img",
		OutputPath: tailOut,
	}, nil); err == nil {
		t.Fatalf("expected Restore to refuse missing tail slice")
	}
	if _, err := os.Stat(tailOut); err == nil {
		t.Fatalf("tail-truncated restore must not create output file")
	}

	// 6. Changing slice_size on a directory that already has old slices (of004 -> of002) MUST fail fast!
	tfDiffSlice := tf
	tfDiffSlice.SliceSize = "128K"
	if _, err := Upload(ctx, client, UploadRequest{
		TaskID:      "e2e-conflict-plan",
		SourcePath:  srcPath,
		Destination: remoteRef,
		Transfer:    tfDiffSlice,
		LogDir:      logDir,
	}, nil); err == nil {
		t.Fatalf("expected Upload to refuse mixing incompatible slice plans in same directory")
	}

	// 7. Missing middle slice check
	makeNonPeriodicFile(t, part4, 8*1024, 1)
	_ = os.Remove(part2)
	missingOut := filepath.Join(tmp, "should_not_exist.bin")
	if _, err := Restore(ctx, client, RestoreRequest{
		TaskID:     "e2e-restore-gap",
		RemoteDir:  remoteRef,
		BaseName:   "sample_img",
		OutputPath: missingOut,
	}, nil); err == nil {
		t.Fatalf("expected Restore to refuse missing middle slice")
	}
	if _, err := os.Stat(missingOut); err == nil {
		t.Fatalf("missing slice restore should not create output file")
	}

	// 8. Same BaseName + different Ext separation (dual.iso vs dual.img in same dir)
	dualDir := filepath.Join(remoteRoot, "dual")
	_ = os.MkdirAll(dualDir, 0o755)
	dualRef := ":local:" + filepath.ToSlash(dualDir)
	isoSrc := filepath.Join(tmp, "dual.iso")
	imgSrc := filepath.Join(tmp, "dual.img")
	isoMD5 := makeNonPeriodicFile(t, isoSrc, 96*1024, 111)
	imgMD5 := makeNonPeriodicFile(t, imgSrc, 80*1024, 222)
	if _, err := Upload(ctx, client, UploadRequest{TaskID: "d1", SourcePath: isoSrc, Destination: dualRef, Transfer: tf, LogDir: logDir}, nil); err != nil {
		t.Fatalf("upload dual.iso failed: %v", err)
	}
	if _, err := Upload(ctx, client, UploadRequest{TaskID: "d2", SourcePath: imgSrc, Destination: dualRef, Transfer: tf, LogDir: logDir}, nil); err != nil {
		t.Fatalf("upload dual.img failed: %v", err)
	}
	dualGroups, err := ListSliceGroups(ctx, client, dualRef)
	if err != nil {
		t.Fatal(err)
	}
	if len(dualGroups) != 2 || !dualGroups[0].Complete || !dualGroups[1].Complete {
		t.Fatalf("expected 2 distinct complete groups for dual.img & dual.iso, got: %+v", dualGroups)
	}
	// Ambiguous BaseName "dual" must be rejected
	if _, err := Restore(ctx, client, RestoreRequest{TaskID: "d-amb", RemoteDir: dualRef, BaseName: "dual", OutputPath: filepath.Join(tmp, "amb.out")}, nil); err == nil {
		t.Fatalf("expected ambiguous base name 'dual' to be rejected")
	}
	// Exact SuggestedName restores each independently
	isoOut := filepath.Join(tmp, "out_dual.iso")
	imgOut := filepath.Join(tmp, "out_dual.img")
	if rs, err := Restore(ctx, client, RestoreRequest{TaskID: "d-iso", RemoteDir: dualRef, BaseName: "dual.iso", OutputPath: isoOut, ExpectedMD5: isoMD5}, nil); err != nil || rs.MD5 != isoMD5 {
		t.Fatalf("restore dual.iso failed: %v", err)
	}
	if rs, err := Restore(ctx, client, RestoreRequest{TaskID: "d-img", RemoteDir: dualRef, BaseName: "dual.img", OutputPath: imgOut, ExpectedMD5: imgMD5}, nil); err != nil || rs.MD5 != imgMD5 {
		t.Fatalf("restore dual.img failed: %v", err)
	}

	// 9. Backward compatibility with legacy *.part001.bin slices (no ofNNN suffix)
	legacyDir := filepath.Join(remoteRoot, "legacy")
	_ = os.MkdirAll(legacyDir, 0o755)
	legacyRef := ":local:" + filepath.ToSlash(legacyDir)
	_ = os.WriteFile(filepath.Join(legacyDir, "old.part001.bin"), []byte("hello-"), 0o600)
	_ = os.WriteFile(filepath.Join(legacyDir, "old.part002.bin"), []byte("world"), 0o600)
	legGroups, err := ListSliceGroups(ctx, client, legacyRef)
	if err != nil || len(legGroups) != 1 || !legGroups[0].Complete || !legGroups[0].LegacyFormat {
		t.Fatalf("legacy slices should parse cleanly as LegacyFormat=true: err=%v groups=%+v", err, legGroups)
	}
	legOut := filepath.Join(tmp, "legacy_out.bin")
	if _, err := Restore(ctx, client, RestoreRequest{TaskID: "leg-rs", RemoteDir: legacyRef, BaseName: "old", OutputPath: legOut}, nil); err != nil {
		t.Fatalf("legacy restore failed: %v", err)
	}
	if got, _ := os.ReadFile(legOut); string(got) != "hello-world" {
		t.Fatalf("legacy restore content mismatch: %q", string(got))
	}

	// 10. Direct mode upload + full check catching corruption without deleting local source
	directSrc := filepath.Join(tmp, "small.bin")
	makeNonPeriodicFile(t, directSrc, 64*1024, 999)
	directRemoteDir := filepath.Join(remoteRoot, "direct")
	directRef := ":local:" + filepath.ToSlash(directRemoteDir)
	tfDirect := config.DefaultProfile().Transfer
	tfDirect.SliceMode = "never"
	tfDirect.VerifyMode = "full"
	tfDirect.DeleteLocal = true

	// Plant corrupt remote mirror with same size & mtime so CopyFile skips and VerifyFile MUST catch it!
	_ = os.MkdirAll(directRemoteDir, 0o755)
	corruptMirror := filepath.Join(directRemoteDir, "small.bin")
	makeNonPeriodicFile(t, corruptMirror, 64*1024, 12345)
	stamp := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	_ = os.Chtimes(directSrc, stamp, stamp)
	_ = os.Chtimes(corruptMirror, stamp, stamp)

	if _, err := Upload(ctx, client, UploadRequest{
		TaskID:      "e2e-direct-corrupt",
		SourcePath:  directSrc,
		Destination: directRef,
		Transfer:    tfDirect,
		LogDir:      logDir,
	}, nil); err == nil {
		t.Fatalf("expected full verify to catch corrupted remote mirror")
	}
	if _, err := os.Stat(directSrc); err != nil {
		t.Fatalf("local source must NEVER be deleted when verification fails")
	}

	// Clean direct upload records FileMD5 in both result and receipt
	cleanDirectSrc := filepath.Join(tmp, "clean_direct.bin")
	cleanMD5 := makeNonPeriodicFile(t, cleanDirectSrc, 32*1024, 555)
	tfDirectKeep := tfDirect
	tfDirectKeep.DeleteLocal = false
	dRes, err := Upload(ctx, client, UploadRequest{
		TaskID:      "e2e-direct-ok",
		SourcePath:  cleanDirectSrc,
		Destination: directRef,
		Transfer:    tfDirectKeep,
		LogDir:      logDir,
	}, nil)
	if err != nil {
		t.Fatalf("clean direct upload failed: %v", err)
	}
	if dRes.MD5 != cleanMD5 {
		t.Fatalf("direct upload MD5 mismatch: got=%s want=%s", dRes.MD5, cleanMD5)
	}
}

func TestEmbeddedCryptChunkerEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(func() {
		rclone.ActiveSession().LoadEmpty()
	})

	storeDir := filepath.ToSlash(filepath.Join(tmp, "cipher_store"))
	_ = os.MkdirAll(storeDir, 0o755)
	confPath := filepath.Join(tmp, "rclone.conf")
	obsPass := obscure.MustObscure("test-crypt-pass")
	confBody := "[raw]\ntype = local\n\n[enc]\ntype = crypt\nremote = raw:" + storeDir + "\npassword = " + obsPass + "\n\n[split]\ntype = chunker\nremote = enc:\nchunk_size = 32K\n"
	if err := os.WriteFile(confPath, []byte(confBody), 0o600); err != nil {
		t.Fatal(err)
	}

	tf := config.DefaultProfile().Transfer
	tf.SliceMode = "always"
	tf.SliceSize = "64K"
	tf.HardMaxSlice = "0"
	tf.VerifyMode = "full"
	tf.Retries = 1

	client, err := rclone.NewClient("", confPath, filepath.Join(tmp, "cache"), tf)
	if err != nil {
		t.Fatalf("NewClient crypt/chunker failed: %v", err)
	}

	srcPath := filepath.Join(tmp, "backup.tar")
	srcMD5 := makeNonPeriodicFile(t, srcPath, 150*1024, 7777)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	res, err := Upload(ctx, client, UploadRequest{
		TaskID:      "e2e-crypt-up",
		SourcePath:  srcPath,
		Destination: "split:disk_backups",
		Transfer:    tf,
		LogDir:      filepath.Join(tmp, "logs"),
	}, nil)
	if err != nil {
		t.Fatalf("crypt+chunker Upload failed: %v", err)
	}
	if res.PartCount != 3 || res.MD5 != srcMD5 {
		t.Fatalf("expected 3 slices & MD5=%s, got parts=%d md5=%s", srcMD5, res.PartCount, res.MD5)
	}

	// Re-run resume over crypt+chunker (uses progressive verified receipt + RemoteMD5/readback)
	resResume, err := Upload(ctx, client, UploadRequest{
		TaskID:      "e2e-crypt-resume",
		SourcePath:  srcPath,
		Destination: "split:disk_backups",
		Transfer:    tf,
		LogDir:      filepath.Join(tmp, "logs"),
	}, nil)
	if err != nil {
		t.Fatalf("crypt+chunker Resume failed: %v", err)
	}
	if resResume.SkippedParts != 3 || resResume.MD5 != srcMD5 {
		t.Fatalf("expected all 3 slices skipped via verified hash & MD5=%s, got skipped=%d md5=%s", srcMD5, resResume.SkippedParts, resResume.MD5)
	}

	outPath := filepath.Join(tmp, "restored_backup.tar")
	rs, err := Restore(ctx, client, RestoreRequest{
		TaskID:      "e2e-crypt-rs",
		RemoteDir:   "split:disk_backups",
		BaseName:    "backup.tar",
		OutputPath:  outPath,
		ExpectedMD5: srcMD5,
	}, nil)
	if err != nil {
		t.Fatalf("crypt+chunker Restore failed: %v", err)
	}
	if rs.MD5 != srcMD5 {
		t.Fatalf("restored crypt MD5 mismatch: got=%s want=%s", rs.MD5, srcMD5)
	}
}
