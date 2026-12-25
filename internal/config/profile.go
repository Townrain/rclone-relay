package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Profile defines a complete, vendor-neutral configuration preset.
type Profile struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Rclone      RcloneConfig   `json:"rclone"`
	Transfer    TransferConfig `json:"transfer"`
	Gateway     GatewayConfig  `json:"gateway"`
}

type RcloneConfig struct {
	BinaryPath       string `json:"binary_path"`
	ConfigPath       string `json:"config_path"`
	CacheDir         string `json:"cache_dir"`
	Remote           string `json:"remote"`
	RemotePath       string `json:"remote_path"`
	ChunkCheckRemote string `json:"chunk_check_remote,omitempty"`
}

type TransferConfig struct {
	SliceMode       string `json:"slice_mode"`              // auto | always | never
	SliceThreshold  string `json:"slice_threshold"`         // e.g. "8G", "0" = disabled in auto mode
	SliceSize       string `json:"slice_size"`              // e.g. "7G", "512M"
	HardMaxSlice    string `json:"hard_max_slice"`          // e.g. "8G", "0" = no upper cap
	ParityShards    int    `json:"parity_shards,omitempty"` // 0 = disabled, 1..32 = systematic Reed-Solomon parity slices
	Resume          bool   `json:"resume"`
	VerifyMode      string `json:"verify_mode"`             // full | sample | quick | none
	DeleteLocal     bool   `json:"delete_local"`
	Transfers       int    `json:"transfers"`
	BandwidthLimit  string `json:"bwlimit"`                 // e.g. "20M", "0" = unlimited
	Retries         int    `json:"retries"`
	LowLevelRetries int    `json:"low_level_retries"`
	TimeoutSec      int    `json:"timeout_sec"`
	ContimeoutSec   int    `json:"contimeout_sec"`
	StallSeconds    int    `json:"stall_seconds"`
}

type GatewayConfig struct {
	Type              string   `json:"type"` // none | openlist | http
	Name              string   `json:"name"`
	Host              string   `json:"host"`
	Port              int      `json:"port"`
	HealthPath        string   `json:"health_path"`
	StartCommand      string   `json:"start_command"`
	StartArgs         []string `json:"start_args"`
	WorkDir           string   `json:"work_dir"`
	StartupTimeoutSec int      `json:"startup_timeout_sec"`
}

type ProfileEntry struct {
	ID          string  `json:"id"`
	Path        string  `json:"path"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Profile     Profile `json:"profile"`
}

// DefaultProfile returns a brand-neutral baseline profile with no hardcoded provider limits or gateway.
func DefaultProfile() Profile {
	return Profile{
		Name:        "通用直连",
		Description: "不依赖任何网关，直连 rclone.conf 中的任意远端",
		Rclone: RcloneConfig{
			RemotePath: "backups",
		},
		Transfer: TransferConfig{
			SliceMode:       "auto",
			SliceThreshold:  "0",
			SliceSize:       "4G",
			HardMaxSlice:    "0",
			Resume:          true,
			VerifyMode:      "full",
			DeleteLocal:     false,
			Transfers:       3,
			BandwidthLimit:  "0",
			Retries:         10,
			LowLevelRetries: 20,
			TimeoutSec:      600,
			ContimeoutSec:   60,
			StallSeconds:    20,
		},
		Gateway: GatewayConfig{
			Type:              "none",
			StartupTimeoutSec: 15,
		},
	}
}

// LoadProfile reads a JSON profile overlaid on DefaultProfile().
func LoadProfile(path string) (Profile, error) {
	p := DefaultProfile()
	raw, err := os.ReadFile(path)
	if err != nil {
		return p, fmt.Errorf("读取配置预设失败: %w", err)
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, fmt.Errorf("解析配置预设失败 (%s): %w", path, err)
	}
	if err := p.Validate(); err != nil {
		return p, err
	}
	return p, nil
}

// SaveProfile writes a profile atomically.
func SaveProfile(path string, p Profile) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ListProfiles loads all valid JSON profiles under dir.
func ListProfiles(dir string) ([]ProfileEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []ProfileEntry
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		p, err := LoadProfile(full)
		if err != nil {
			continue
		}
		id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		id = strings.TrimSuffix(id, ".example")
		out = append(out, ProfileEntry{
			ID:          id,
			Path:        full,
			Name:        p.Name,
			Description: p.Description,
			Profile:     p,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Validate enforces parameter invariants across transfer and gateway settings.
func (p *Profile) Validate() error {
	p.Transfer.SliceMode = strings.ToLower(strings.TrimSpace(p.Transfer.SliceMode))
	if p.Transfer.SliceMode == "" {
		p.Transfer.SliceMode = "auto"
	}
	switch p.Transfer.SliceMode {
	case "auto", "always", "never":
	default:
		return fmt.Errorf("无效的分片模式: %q（可选: auto / always / never）", p.Transfer.SliceMode)
	}

	p.Transfer.VerifyMode = strings.ToLower(strings.TrimSpace(p.Transfer.VerifyMode))
	if p.Transfer.VerifyMode == "" {
		p.Transfer.VerifyMode = "full"
	}
	switch p.Transfer.VerifyMode {
	case "full", "sample", "quick", "none":
	default:
		return fmt.Errorf("无效的校验档位: %q（可选: full / sample / quick / none）", p.Transfer.VerifyMode)
	}
	if p.Transfer.DeleteLocal && p.Transfer.VerifyMode == "none" {
		return errors.New("启用「校验通过后删除本地源文件」时，不允许将校验档位设为 none（不校验）")
	}
	if p.Transfer.ParityShards < 0 {
		p.Transfer.ParityShards = 0
	}
	if p.Transfer.ParityShards > 32 {
		return fmt.Errorf("纠删冗余片数 parity_shards 应在 0..32 之间，当前为 %d", p.Transfer.ParityShards)
	}

	thresh, err := ParseByteSize(p.Transfer.SliceThreshold)
	if err != nil {
		return fmt.Errorf("分片阈值无效: %w", err)
	}
	sliceSz, err := ParseByteSize(p.Transfer.SliceSize)
	if err != nil {
		return fmt.Errorf("分片大小无效: %w", err)
	}
	hardMax, err := ParseByteSize(p.Transfer.HardMaxSlice)
	if err != nil {
		return fmt.Errorf("分片硬上限无效: %w", err)
	}
	if p.Transfer.SliceMode == "always" || (p.Transfer.SliceMode == "auto" && thresh > 0) {
		if sliceSz <= 0 {
			return errors.New("启用分片时，分片大小必须大于 0")
		}
		if hardMax > 0 && sliceSz > hardMax {
			return fmt.Errorf("分片大小 %s 超过当前预设允许的硬上限 %s", FormatBytes(sliceSz), FormatBytes(hardMax))
		}
	}

	if _, err := NormalizeBandwidth(p.Transfer.BandwidthLimit); err != nil {
		return err
	}

	if p.Transfer.Transfers < 1 {
		p.Transfer.Transfers = 1
	}
	if p.Transfer.Transfers > 32 {
		return fmt.Errorf("并发数 transfers 应在 1..32 之间，当前为 %d", p.Transfer.Transfers)
	}
	if p.Transfer.Retries < 0 {
		p.Transfer.Retries = 0
	}
	if p.Transfer.LowLevelRetries < 0 {
		p.Transfer.LowLevelRetries = 0
	}
	if p.Transfer.TimeoutSec <= 0 {
		p.Transfer.TimeoutSec = 600
	}
	if p.Transfer.ContimeoutSec <= 0 {
		p.Transfer.ContimeoutSec = 60
	}
	if p.Transfer.StallSeconds <= 0 {
		p.Transfer.StallSeconds = 20
	}

	p.Gateway.Type = strings.ToLower(strings.TrimSpace(p.Gateway.Type))
	if p.Gateway.Type == "" {
		p.Gateway.Type = "none"
	}
	switch p.Gateway.Type {
	case "none":
	case "openlist", "http":
		if strings.TrimSpace(p.Gateway.Host) == "" {
			p.Gateway.Host = "127.0.0.1"
		}
		if p.Gateway.Port <= 0 || p.Gateway.Port > 65535 {
			if p.Gateway.Type == "openlist" {
				p.Gateway.Port = 5244
			} else {
				return fmt.Errorf("网关端口无效: %d", p.Gateway.Port)
			}
		}
		if p.Gateway.Type == "openlist" && p.Gateway.HealthPath == "" {
			p.Gateway.HealthPath = "/ping"
		}
	default:
		return fmt.Errorf("不支持的网关类型: %q（可选: none / openlist / http）", p.Gateway.Type)
	}
	if p.Gateway.StartupTimeoutSec <= 0 {
		p.Gateway.StartupTimeoutSec = 15
	}
	return nil
}

// Destination builds the rclone remote destination string "remote:path".
func Destination(remote, remotePath string) (string, error) {
	r := strings.TrimSpace(remote)
	p := strings.TrimSpace(remotePath)
	// Support passing full "remote:path" directly in remotePath if remote is empty.
	if r == "" && strings.Contains(p, ":") {
		return strings.TrimRight(p, "/"), nil
	}
	r = strings.TrimSuffix(r, ":")
	if r == "" {
		return "", errors.New("未指定目标 rclone remote")
	}
	p = strings.Trim(p, "/")
	if p == "" {
		return "", fmt.Errorf("目标路径不能为空（禁止直接操作远端根目录 %s:）", r)
	}
	return r + ":" + p, nil
}
