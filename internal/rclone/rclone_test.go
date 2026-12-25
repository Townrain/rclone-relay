package rclone

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMemoryStoragePlainAndEncryptedRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	plainPath := filepath.Join(tmp, "rclone.conf")
	sample := `
[raw]
type = memory

[enc]
type = crypt
remote = raw:vault
password = DUMMY_OBSCURED_TEST_PASSWORD_0000

[chunked]
type = chunker
remote = enc:
chunk_size = 64K
`
	if err := os.WriteFile(plainPath, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}

	isConf, isEnc := LooksLikeRcloneConf(plainPath)
	if !isConf || isEnc {
		t.Fatalf("expected plain rclone.conf detection, got isConf=%v isEnc=%v", isConf, isEnc)
	}

	sess := ActiveSession()
	remotes, err := sess.LoadFile(plainPath, "")
	if err != nil {
		t.Fatalf("LoadFile plain failed: %v", err)
	}
	if len(remotes) != 3 {
		t.Fatalf("expected 3 remotes, got %d", len(remotes))
	}

	// Export encrypted using official rclone RCLONE_ENCRYPT_V0 format
	encPath := filepath.Join(tmp, "encrypted.conf")
	if err := sess.ExportEncrypted(encPath, "my-secret-pass-2026"); err != nil {
		t.Fatalf("ExportEncrypted failed: %v", err)
	}

	isConf, isEnc = LooksLikeRcloneConf(encPath)
	if !isConf || !isEnc {
		t.Fatalf("expected encrypted rclone.conf detection, got isConf=%v isEnc=%v", isConf, isEnc)
	}

	// Without password must return ErrConfigPasswordRequired (never block on stdin!)
	t.Setenv("RCLONE_CONFIG_PASS", "")
	if _, err := sess.LoadFile(encPath, ""); !errors.Is(err, ErrConfigPasswordRequired) {
		t.Fatalf("expected ErrConfigPasswordRequired, got %v", err)
	}

	// Wrong password must fail cleanly
	if _, err := sess.LoadFile(encPath, "wrong-password"); err == nil {
		t.Fatalf("expected wrong password to fail")
	}

	// Correct password unlocks purely in memory
	unlocked, err := sess.LoadFile(encPath, "my-secret-pass-2026")
	if err != nil {
		t.Fatalf("LoadFile encrypted with correct password failed: %v", err)
	}
	if len(unlocked) != 3 {
		t.Fatalf("expected 3 unlocked remotes, got %d", len(unlocked))
	}
	_, encFlag, cnt := sess.Info()
	if !encFlag || cnt != 3 {
		t.Fatalf("unexpected session info: enc=%v cnt=%d", encFlag, cnt)
	}
	sess.LoadEmpty()
}

func TestMemoryStorageMultilineINIAndSerialize(t *testing.T) {
	raw := "[myssh]\n" +
		"type = sftp\n" +
		"host = example.invalid\n" +
		"key_pem = -----BEGIN OPENSSH PRIVATE KEY-----\n" +
		"    line2-base64-payload\n" +
		"    -----END OPENSSH PRIVATE KEY-----\n"

	st := NewMemoryStorage()
	st.ParseINI([]byte(raw))
	got, ok := st.GetValue("myssh", "key_pem")
	want := "-----BEGIN OPENSSH PRIVATE KEY-----\nline2-base64-payload\n-----END OPENSSH PRIVATE KEY-----"
	if !ok || got != want {
		t.Fatalf("multiline parse mismatch:\ngot:  %q\nwant: %q", got, want)
	}

	serialized, err := st.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	st2 := NewMemoryStorage()
	st2.ParseINI([]byte(serialized))
	got2, ok := st2.GetValue("myssh", "key_pem")
	if !ok || got2 != want {
		t.Fatalf("multiline serialize round-trip mismatch:\ngot:  %q\nwant: %q", got2, want)
	}
}
