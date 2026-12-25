package rclone

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"

	rclonefs "github.com/rclone/rclone/fs"
	rclonecache "github.com/rclone/rclone/fs/cache"
	rcloneconfig "github.com/rclone/rclone/fs/config"
	"rclone-relay/internal/config"
)

// ErrConfigPasswordRequired signals that the rclone.conf file is encrypted (RCLONE_ENCRYPT_V0)
// and requires a password before it can be unlocked into memory.
var ErrConfigPasswordRequired = errors.New("该 rclone.conf 已启用密码加密（RCLONE_ENCRYPT_V0），请输入解密密码（CLI 可设置环境变量 RCLONE_CONFIG_PASS）")

// MemoryStorage implements github.com/rclone/rclone/fs/config.Storage purely in RAM.
// It never writes to %APPDATA% and never mutates the user's USB rclone.conf on Save().
type MemoryStorage struct {
	mu       sync.RWMutex
	sections map[string]map[string]string
	order    []string
}

func NewMemoryStorage() *MemoryStorage {
	return &MemoryStorage{
		sections: map[string]map[string]string{},
	}
}

func (s *MemoryStorage) GetSectionList() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.order))
	copy(out, s.order)
	return out
}

func (s *MemoryStorage) HasSection(section string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.sections[section]
	return ok
}

func (s *MemoryStorage) DeleteSection(section string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sections, section)
	for i, name := range s.order {
		if name == section {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

func (s *MemoryStorage) GetKeyList(section string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sec := s.sections[section]
	if len(sec) == 0 {
		return nil
	}
	keys := make([]string, 0, len(sec))
	for k := range sec {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (s *MemoryStorage) GetValue(section, key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sec := s.sections[section]
	if sec == nil {
		return "", false
	}
	v, ok := sec[key]
	return v, ok
}

func (s *MemoryStorage) SetValue(section, key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sec := s.sections[section]
	if sec == nil {
		sec = map[string]string{}
		s.sections[section] = sec
		s.order = append(s.order, section)
	}
	sec[key] = value
}

func (s *MemoryStorage) DeleteKey(section, key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	sec := s.sections[section]
	if sec == nil {
		return false
	}
	_, ok := sec[key]
	delete(sec, key)
	return ok
}

func (s *MemoryStorage) Load() error { return nil }
func (s *MemoryStorage) Save() error { return nil }

func (s *MemoryStorage) Serialize() (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var b strings.Builder
	for _, secName := range s.order {
		sec := s.sections[secName]
		if sec == nil {
			continue
		}
		b.WriteString("[" + secName + "]\n")
		keys := make([]string, 0, len(sec))
		for k := range sec {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := sec[k]
			if strings.Contains(v, "\n") {
				lines := strings.Split(strings.ReplaceAll(v, "\r\n", "\n"), "\n")
				b.WriteString(k + " = " + lines[0] + "\n")
				for _, cont := range lines[1:] {
					b.WriteString("    " + cont + "\n")
				}
			} else {
				b.WriteString(k + " = " + v + "\n")
			}
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// ParseINI populates the in-memory store from plain INI bytes.
// Supports rclone/goconfig multiline values (indented continuation lines and trailing '\' continuations).
func (s *MemoryStorage) ParseINI(raw []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sections = map[string]map[string]string{}
	s.order = nil

	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var curName string
	var lastKey string
	var backslashCont bool
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		rawLine := strings.TrimRight(sc.Text(), "\r")
		trimmed := strings.TrimSpace(rawLine)

		if backslashCont && curName != "" && lastKey != "" {
			if strings.HasSuffix(trimmed, `\`) {
				s.sections[curName][lastKey] += "\n" + strings.TrimSuffix(trimmed, `\`)
				backslashCont = true
			} else {
				s.sections[curName][lastKey] += "\n" + trimmed
				backslashCont = false
			}
			continue
		}

		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}

		// Indented continuation line (goconfig multiline value syntax, e.g. SSH PEM keys with base64 '=' padding / JSON)
		if curName != "" && lastKey != "" && (strings.HasPrefix(rawLine, " ") || strings.HasPrefix(rawLine, "\t")) {
			alreadyMultiline := strings.Contains(s.sections[curName][lastKey], "\n")
			base64Padded := strings.HasSuffix(trimmed, "=") && !strings.ContainsAny(trimmed, " \t")
			if alreadyMultiline || base64Padded || !strings.Contains(trimmed, "=") ||
				strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "{") ||
				strings.HasPrefix(trimmed, "}") || strings.HasPrefix(trimmed, `"`) {
				s.sections[curName][lastKey] += "\n" + trimmed
				continue
			}
		}

		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			name := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			lastKey = ""
			if name == "" {
				curName = ""
				continue
			}
			curName = name
			if _, exists := s.sections[curName]; !exists {
				s.sections[curName] = map[string]string{}
				s.order = append(s.order, curName)
			}
			continue
		}
		if curName == "" {
			continue
		}
		idx := strings.IndexByte(trimmed, '=')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(trimmed[:idx])
		v := strings.TrimSpace(trimmed[idx+1:])
		if k != "" {
			if strings.HasSuffix(v, `\`) {
				v = strings.TrimSuffix(v, `\`)
				backslashCont = true
			}
			s.sections[curName][k] = v
			lastKey = k
		}
	}
}

// Remotes returns sorted remote summaries with wrapper chains resolved (never exposes secrets).
func (s *MemoryStorage) Remotes() []config.RemoteInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()

	resolveChain := func(start string) []string {
		var chain []string
		visited := map[string]bool{}
		name := start
		for name != "" && !visited[name] {
			visited[name] = true
			sec := s.sections[name]
			if sec == nil {
				break
			}
			typ := sec["type"]
			chain = append(chain, fmt.Sprintf("%s(%s)", name, typ))
			rem := sec["remote"]
			colon := strings.IndexByte(rem, ':')
			if colon <= 0 {
				break
			}
			name = rem[:colon]
		}
		return chain
	}

	names := make([]string, len(s.order))
	copy(names, s.order)
	sort.Strings(names)
	out := make([]config.RemoteInfo, 0, len(names))
	for _, name := range names {
		sec := s.sections[name]
		if sec == nil {
			continue
		}
		out = append(out, config.RemoteInfo{
			Name:       name,
			Type:       sec["type"],
			Underlying: sec["remote"],
			Chain:      resolveChain(name),
		})
	}
	return out
}

// ConfigSession manages the active in-memory rclone.conf across the whole process.
type ConfigSession struct {
	mu          sync.RWMutex
	sourcePath  string
	encrypted   bool
	store       *MemoryStorage
	initialized bool
}

var globalSession = &ConfigSession{
	store: NewMemoryStorage(),
}

// ActiveSession returns the singleton in-memory rclone config session.
func ActiveSession() *ConfigSession {
	return globalSession
}

// LooksLikeRcloneConf inspects a file safely (reading at most 64KB) to detect whether a dropped file
// is a plain or rclone-encrypted rclone.conf rather than a data/backup file.
func LooksLikeRcloneConf(path string) (isConf bool, encrypted bool) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() == 0 || fi.Size() > 16*1024*1024 {
		return false, false
	}
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer f.Close()

	buf := make([]byte, 64*1024)
	n, _ := f.Read(buf)
	raw := bytes.TrimPrefix(buf[:n], []byte{0xEF, 0xBB, 0xBF})
	if bytes.Contains(raw, []byte("RCLONE_ENCRYPT_V0:")) {
		return true, true
	}
	// Check for INI section + type = ... key (standard rclone.conf fingerprint)
	hasSection := false
	hasType := false
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && len(line) > 2 {
			hasSection = true
			continue
		}
		if hasSection {
			low := strings.ToLower(line)
			if strings.HasPrefix(low, "type") {
				rest := strings.TrimSpace(low[len("type"):])
				if strings.HasPrefix(rest, "=") && len(strings.TrimSpace(rest[1:])) > 0 {
					hasType = true
					break
				}
			}
		}
	}
	if hasSection && hasType {
		return true, false
	}
	// Also treat explicit *.conf files with valid INI sections as config files
	lowPath := strings.ToLower(path)
	if (strings.HasSuffix(lowPath, "rclone.conf") || strings.HasSuffix(lowPath, ".conf")) && hasSection {
		return true, false
	}
	return false, false
}

// IsEncryptedFile checks if the file uses rclone's RCLONE_ENCRYPT_V0 format.
func IsEncryptedFile(path string) bool {
	_, enc := LooksLikeRcloneConf(path)
	return enc
}

// LoadFile reads a plain or RCLONE_ENCRYPT_V0-encrypted rclone.conf strictly into memory
// and installs it into the embedded rclone runtime without touching %APPDATA%.
func (cs *ConfigSession) LoadFile(path string, password string) ([]config.RemoteInfo, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		cs.mu.Lock()
		cs.sourcePath = ""
		cs.encrypted = false
		cs.store = NewMemoryStorage()
		cs.installLocked()
		cs.mu.Unlock()
		return nil, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 rclone.conf 失败 (%s): %w", path, err)
	}

	isEnc := bytes.Contains(raw, []byte("RCLONE_ENCRYPT_V0:"))
	var plain []byte
	if isEnc {
		pass := password
		if pass == "" {
			pass = os.Getenv("RCLONE_CONFIG_PASS")
		}
		if strings.TrimSpace(pass) == "" {
			return nil, ErrConfigPasswordRequired
		}
		plain, err = decryptRcloneConfBytes(raw, pass)
		if err != nil {
			return nil, fmt.Errorf("解密 rclone.conf 失败（请检查密码是否正确）: %w", err)
		}
	} else {
		plain = raw
	}

	store := NewMemoryStorage()
	store.ParseINI(plain)

	cs.mu.Lock()
	cs.sourcePath = path
	cs.encrypted = isEnc
	cs.store = store
	cs.installLocked()
	cs.mu.Unlock()

	return store.Remotes(), nil
}

// LoadEmpty clears the active config to an empty in-memory store (still supports :local: / :memory: specs).
func (cs *ConfigSession) LoadEmpty() {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.sourcePath = ""
	cs.encrypted = false
	cs.store = NewMemoryStorage()
	cs.installLocked()
}

func (cs *ConfigSession) installLocked() {
	// SetConfigPath must be non-empty so rclone's SetData() installs our in-memory Storage
	// (rclone skips SetData when configPath == ""). MemoryStorage.Load/Save never touch disk.
	p := cs.sourcePath
	if p == "" {
		p = "rclone-relay-memory.conf"
	}
	_ = rcloneconfig.SetConfigPath(p)
	rcloneconfig.SetData(cs.store)
	rclonecache.Clear()
	cs.initialized = true
}

// Remotes returns the parsed remotes currently loaded in RAM.
func (cs *ConfigSession) Remotes() []config.RemoteInfo {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	if cs.store == nil {
		return nil
	}
	return cs.store.Remotes()
}

// Info reports the active config path and whether it was decrypted from an encrypted file.
func (cs *ConfigSession) Info() (sourcePath string, encrypted bool, count int) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	if cs.store != nil {
		count = len(cs.store.GetSectionList())
	}
	return cs.sourcePath, cs.encrypted, count
}

// ExportEncrypted writes the currently loaded in-memory config to dstPath using official
// rclone RCLONE_ENCRYPT_V0 format (NaCl secretbox + scrypt), compatible with official rclone CLI too.
func (cs *ConfigSession) ExportEncrypted(dstPath, password string) error {
	if strings.TrimSpace(password) == "" {
		return errors.New("加密密码不能为空")
	}
	cs.mu.RLock()
	store := cs.store
	cs.mu.RUnlock()
	if store == nil || len(store.GetSectionList()) == 0 {
		return errors.New("当前内存中没有已加载的远端配置可导出")
	}
	plainStr, err := store.Serialize()
	if err != nil {
		return err
	}
	encBytes, err := encryptRcloneConfBytes([]byte(plainStr), password)
	if err != nil {
		return err
	}
	return os.WriteFile(dstPath, encBytes, 0o600)
}

var cryptConfigMu sync.Mutex

func decryptRcloneConfBytes(raw []byte, password string) ([]byte, error) {
	cryptConfigMu.Lock()
	defer cryptConfigMu.Unlock()
	defer rcloneconfig.ClearConfigPassword()

	// Never allow rclone to prompt on stdin (fatal in GUI mode); return clean error on wrong password.
	rclonefs.GetConfig(context.Background()).AskPassword = false
	if err := rcloneconfig.SetConfigPassword(password); err != nil {
		return nil, err
	}
	r, err := rcloneconfig.Decrypt(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func encryptRcloneConfBytes(plain []byte, password string) ([]byte, error) {
	cryptConfigMu.Lock()
	defer cryptConfigMu.Unlock()
	defer rcloneconfig.ClearConfigPassword()

	if err := rcloneconfig.SetConfigPassword(password); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := rcloneconfig.Encrypt(bytes.NewReader(plain), &out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
