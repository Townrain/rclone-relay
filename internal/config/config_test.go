package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseByteSize(t *testing.T) {
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"0", 0, false},
		{"", 0, false},
		{"512", 512, false},
		{"64K", 64 * KiB, false},
		{"500M", 500 * MiB, false},
		{"7G", 7 * GiB, false},
		{"7.5GB", int64(7.5 * float64(GiB)), false},
		{"1.5GiB", int64(1.5 * float64(GiB)), false},
		{"2T", 2 * TiB, false},
		{"-5G", 0, true},
		{"abc", 0, true},
		{"10X", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseByteSize(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseByteSize(%q) err=%v wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("ParseByteSize(%q)=%d want %d", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeBandwidth(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "", false},
		{"0", "", false},
		{"off", "", false},
		{"20M", "20M", false},
		{"2.5M", "2.5M", false},
		{"500K", "500K", false},
		{"10M:off", "10M:off", false},
		{"fast", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeBandwidth(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeBandwidth(%q) err=%v wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("NormalizeBandwidth(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestProfileValidateAndDestination(t *testing.T) {
	p := DefaultProfile()
	if err := p.Validate(); err != nil {
		t.Fatalf("DefaultProfile should validate cleanly: %v", err)
	}

	p.Transfer.SliceMode = "always"
	p.Transfer.SliceSize = "9G"
	p.Transfer.HardMaxSlice = "8G"
	if err := p.Validate(); err == nil {
		t.Fatalf("expected error when slice_size > hard_max_slice")
	}

	p.Transfer.SliceSize = "6G"
	if err := p.Validate(); err != nil {
		t.Fatalf("expected valid when 6G <= 8G: %v", err)
	}

	// Safety invariant: DeleteLocal must NEVER be allowed with VerifyMode == "none"
	p.Transfer.DeleteLocal = true
	p.Transfer.VerifyMode = "none"
	if err := p.Validate(); err == nil {
		t.Fatalf("expected error when delete_local=true with verify_mode=none")
	}
	p.Transfer.VerifyMode = "sample"
	if err := p.Validate(); err != nil {
		t.Fatalf("expected valid when delete_local=true with verify_mode=sample: %v", err)
	}
	p.Transfer.DeleteLocal = false

	if _, err := Destination("mychunk", ""); err == nil {
		t.Fatalf("expected error when remote path is empty (root protection)")
	}
	got, err := Destination("mychunk:", "/backups/disk/")
	if err != nil || got != "mychunk:backups/disk" {
		t.Fatalf("Destination unexpected: got=%q err=%v", got, err)
	}
}

func TestParseRcloneConf(t *testing.T) {
	tmp := t.TempDir()
	conf := filepath.Join(tmp, "rclone.conf")
	body := `
[base]
type = webdav
url = http://127.0.0.1:5244/dav
pass = SECRET_SHOULD_NOT_APPEAR

[enc]
type = crypt
remote = base:vault
password = SECRET2

[split]
type = chunker
remote = enc:
chunk_size = 2G
`
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	remotes, err := ParseRcloneConf(conf)
	if err != nil {
		t.Fatalf("ParseRcloneConf failed: %v", err)
	}
	if len(remotes) != 3 {
		t.Fatalf("expected 3 remotes, got %d", len(remotes))
	}
	var split *RemoteInfo
	for i := range remotes {
		if remotes[i].Name == "split" {
			split = &remotes[i]
		}
	}
	if split == nil || len(split.Chain) != 3 {
		t.Fatalf("expected 3-hop chain for split, got %+v", split)
	}
	if split.Chain[0] != "split(chunker)" || split.Chain[1] != "enc(crypt)" || split.Chain[2] != "base(webdav)" {
		t.Fatalf("unexpected chain: %v", split.Chain)
	}
}
