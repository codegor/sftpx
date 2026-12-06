package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	RelConfig = ".sftpx/config.json"
	RelVSCode = ".vscode/sftp.json"
)

var ErrNoConfig = errors.New(`no config found: run "sftpx init" in the project folder`)

var octalMode = regexp.MustCompile(`^[0-7]{3,4}$`)

var topKeys = []string{"host", "remotePath", "name", "user", "username", "port", "identityFile", "privateKeyPath", "sshPath", "ignore", "mtimeToleranceSec", "fileMode", "dirMode", "watch"}

var watchKeys = []string{"mode", "fallback", "create", "update", "delete", "deleteMax", "quietMs", "maxWaitMs", "pollMs", "probeMin"}

type Watch struct {
	Mode      string `json:"mode"`
	Fallback  string `json:"fallback"`
	Create    bool   `json:"create"`
	Update    bool   `json:"update"`
	Delete    bool   `json:"delete"`
	DeleteMax int    `json:"deleteMax"`
	QuietMs   int    `json:"quietMs"`
	MaxWaitMs int    `json:"maxWaitMs"`
	PollMs    int    `json:"pollMs"`
	ProbeMin  int    `json:"probeMin"`
}

type Config struct {
	Host              string   `json:"host"`
	RemotePath        string   `json:"remotePath"`
	Name              string   `json:"name"`
	User              string   `json:"user"`
	Username          string   `json:"username"`
	Port              int      `json:"port"`
	IdentityFile      string   `json:"identityFile"`
	PrivateKeyPath    string   `json:"privateKeyPath"`
	SSHPath           string   `json:"sshPath"`
	Ignore            []string `json:"ignore"`
	MtimeToleranceSec float64  `json:"mtimeToleranceSec"`
	FileMode          string   `json:"fileMode"`
	DirMode           string   `json:"dirMode"`
	Watch             Watch    `json:"watch"`
	File              string   `json:"-"`
}

// InitOptions.Ignore nil means the default list.
type InitOptions struct {
	Host         string
	RemotePath   string
	User         string
	Port         int
	IdentityFile string
	Ignore       []string
}

type initFile struct {
	Host              string   `json:"host"`
	RemotePath        string   `json:"remotePath"`
	User              string   `json:"user,omitempty"`
	Port              int      `json:"port,omitempty"`
	IdentityFile      string   `json:"identityFile,omitempty"`
	Ignore            []string `json:"ignore"`
	MtimeToleranceSec float64  `json:"mtimeToleranceSec"`
	FileMode          string   `json:"fileMode"`
	DirMode           string   `json:"dirMode"`
	Watch             Watch    `json:"watch"`
}

// Defaults returns the config with every default from SPEC section 4. Ignore stays nil so that
// the VS Code reader can tell an absent key from an empty list.
func Defaults() Config {
	return Config{
		MtimeToleranceSec: 2,
		FileMode:          "644",
		DirMode:           "755",
		Watch: Watch{
			Mode:      "events",
			Fallback:  "poll",
			Create:    true,
			Update:    true,
			Delete:    true,
			DeleteMax: 20,
			QuietMs:   2000,
			MaxWaitMs: 10000,
			PollMs:    500,
			ProbeMin:  10,
		},
	}
}

func Load(startDir string) (*Config, string, string, error) {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return nil, "", "", err
	}
	for {
		cfgPath := filepath.Join(dir, ".sftpx", "config.json")
		data, err := os.ReadFile(cfgPath)
		if err == nil {
			cfg, err := parseSftpx(data)
			if err != nil {
				return nil, "", "", err
			}
			cfg.Name = nameOr(cfg.Name, dir)
			cfg.File = RelConfig
			return cfg, dir, cfgPath, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, "", "", err
		}
		vsPath := filepath.Join(dir, ".vscode", "sftp.json")
		data, err = os.ReadFile(vsPath)
		if err == nil {
			cfg, err := parseVSCode(data)
			if err != nil {
				return nil, "", "", err
			}
			cfg.Name = nameOr(cfg.Name, dir)
			cfg.File = RelVSCode
			return cfg, dir, vsPath, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, "", "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, "", "", ErrNoConfig
		}
		dir = parent
	}
}

func ReadVSCode(root string) (*Config, error) {
	data, err := os.ReadFile(filepath.Join(root, ".vscode", "sftp.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cfg := Defaults()
	if err := decodeTyped(stripComments(data), &cfg, RelVSCode); err != nil {
		return nil, err
	}
	resolveAliases(&cfg)
	return &cfg, nil
}

var drivePath = regexp.MustCompile(`^[A-Za-z]:[/\\]`)

func remoteAbsolute(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "/")
}

func Validate(c *Config, file string) error {
	bad := func(key, problem string) error {
		return fmt.Errorf("%s: %q %s", file, key, problem)
	}
	if strings.TrimSpace(c.Host) == "" {
		return bad("host", "is required")
	}
	if c.RemotePath == "" {
		return bad("remotePath", "is required")
	}
	// Mirrors transport.FakeEnv; the fake remote is a local folder, so its path may be a drive path on Windows.
	if !remoteAbsolute(c.RemotePath) && os.Getenv("SFTPX_FAKE_REMOTE") != "1" {
		hint := ""
		if drivePath.MatchString(c.RemotePath) {
			hint = " (Git Bash rewrote a path that starts with /: run with MSYS_NO_PATHCONV=1, or write a leading //)"
		}
		return bad("remotePath", fmt.Sprintf(`must be an absolute path on the server such as "/var/www/project", got %q%s`, c.RemotePath, hint))
	}
	if c.Port != 0 && (c.Port < 1 || c.Port > 65535) {
		return bad("port", fmt.Sprintf("must be 1 to 65535, got %d", c.Port))
	}
	if c.MtimeToleranceSec < 0 {
		return bad("mtimeToleranceSec", fmt.Sprintf("must be 0 or more, got %g", c.MtimeToleranceSec))
	}
	if !octalMode.MatchString(c.FileMode) {
		return bad("fileMode", fmt.Sprintf("must be an octal mode such as \"644\", got %q", c.FileMode))
	}
	if !octalMode.MatchString(c.DirMode) {
		return bad("dirMode", fmt.Sprintf("must be an octal mode such as \"755\", got %q", c.DirMode))
	}
	w := c.Watch
	if w.Mode != "events" && w.Mode != "poll" {
		return bad("watch.mode", fmt.Sprintf(`must be "events" or "poll", got %q`, w.Mode))
	}
	if w.Fallback != "poll" && w.Fallback != "stop" {
		return bad("watch.fallback", fmt.Sprintf(`must be "poll" or "stop", got %q`, w.Fallback))
	}
	if w.DeleteMax <= 0 {
		return bad("watch.deleteMax", fmt.Sprintf("must be more than 0, got %d", w.DeleteMax))
	}
	if w.QuietMs <= 0 {
		return bad("watch.quietMs", fmt.Sprintf("must be more than 0, got %d", w.QuietMs))
	}
	if w.MaxWaitMs <= 0 {
		return bad("watch.maxWaitMs", fmt.Sprintf("must be more than 0, got %d", w.MaxWaitMs))
	}
	if w.MaxWaitMs < w.QuietMs {
		return fmt.Errorf(`%s: "watch.maxWaitMs" (%d) must not be smaller than "watch.quietMs" (%d)`, file, w.MaxWaitMs, w.QuietMs)
	}
	if w.PollMs <= 0 {
		return bad("watch.pollMs", fmt.Sprintf("must be more than 0, got %d", w.PollMs))
	}
	if w.ProbeMin <= 0 {
		return bad("watch.probeMin", fmt.Sprintf("must be more than 0, got %d", w.ProbeMin))
	}
	return nil
}

func WriteInit(root string, o InitOptions) error {
	ignore := o.Ignore
	if ignore == nil {
		ignore = []string{"node_modules/", "*.log"}
	}
	check := Defaults()
	check.Host = o.Host
	check.RemotePath = o.RemotePath
	check.User = o.User
	check.Port = o.Port
	check.IdentityFile = o.IdentityFile
	check.Ignore = ignore
	if err := Validate(&check, RelConfig); err != nil {
		return err
	}
	f := initFile{
		Host:              o.Host,
		RemotePath:        o.RemotePath,
		User:              o.User,
		Port:              o.Port,
		IdentityFile:      o.IdentityFile,
		Ignore:            ignore,
		MtimeToleranceSec: check.MtimeToleranceSec,
		FileMode:          check.FileMode,
		DirMode:           check.DirMode,
		Watch:             check.Watch,
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Join(root, ".sftpx")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), append(data, '\n'), 0o644); err != nil {
		return err
	}
	return EnsureGitignore(root)
}

func EnsureGitignore(root string) error {
	dir := filepath.Join(root, ".sftpx")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, ".gitignore")
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return os.WriteFile(path, []byte("*\n"), 0o644)
}

func parseSftpx(data []byte) (*Config, error) {
	if err := checkKeys(data); err != nil {
		return nil, err
	}
	cfg := Defaults()
	if err := decodeTyped(data, &cfg, RelConfig); err != nil {
		return nil, err
	}
	resolveAliases(&cfg)
	if err := Validate(&cfg, RelConfig); err != nil {
		return nil, err
	}
	cfg.IdentityFile = expandHome(cfg.IdentityFile)
	cfg.SSHPath = expandHome(cfg.SSHPath)
	return &cfg, nil
}

func parseVSCode(data []byte) (*Config, error) {
	cfg := Defaults()
	if err := decodeTyped(stripComments(data), &cfg, RelVSCode); err != nil {
		return nil, err
	}
	resolveAliases(&cfg)
	if err := Validate(&cfg, RelVSCode); err != nil {
		return nil, err
	}
	cfg.IdentityFile = expandHome(cfg.IdentityFile)
	cfg.SSHPath = expandHome(cfg.SSHPath)
	return &cfg, nil
}

func checkKeys(data []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("%s: not valid JSON: %v", RelConfig, err)
	}
	for _, k := range sortedKeys(top) {
		if !contains(topKeys, k) {
			return fmt.Errorf("%s: unknown key %q", RelConfig, k)
		}
		if k != "watch" {
			continue
		}
		var w map[string]json.RawMessage
		if err := json.Unmarshal(top[k], &w); err != nil {
			return fmt.Errorf(`%s: "watch" must be an object`, RelConfig)
		}
		for _, wk := range sortedKeys(w) {
			if !contains(watchKeys, wk) {
				return fmt.Errorf("%s: unknown key %q", RelConfig, "watch."+wk)
			}
		}
	}
	return nil
}

func decodeTyped(data []byte, cfg *Config, file string) error {
	err := json.Unmarshal(data, cfg)
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return fmt.Errorf("%s: %q has the wrong type (JSON %s)", file, typeErr.Field, typeErr.Value)
	}
	if err != nil {
		return fmt.Errorf("%s: not valid JSON: %v", file, err)
	}
	return nil
}

func resolveAliases(c *Config) {
	if c.User == "" {
		c.User = c.Username
	}
	if c.IdentityFile == "" {
		c.IdentityFile = c.PrivateKeyPath
	}
}

func nameOr(name, root string) string {
	if name != "" {
		return name
	}
	return filepath.Base(root)
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[2:])
}

func stripComments(src []byte) []byte {
	var out bytes.Buffer
	inString := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			out.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				out.WriteByte(src[i])
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			out.WriteByte(c)
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			if i < len(src) {
				out.WriteByte('\n')
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++
		default:
			out.WriteByte(c)
		}
	}
	return out.Bytes()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// RelFile is the config file that was read, relative to the project root.
func (c *Config) RelFile() string {
	if c.File == "" {
		return RelConfig
	}
	return c.File
}
