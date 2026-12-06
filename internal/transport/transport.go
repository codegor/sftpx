package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"sftpx/internal/config"
)

const FakeEnv = "SFTPX_FAKE_REMOTE"

type Remote interface {
	Run(ctx context.Context, script string, stdin io.Reader, stdout, stderr io.Writer) error
	Describe() string
	Path() string
	SSHPath() string
}

type Error struct {
	What     string
	Detail   string
	Hint     string
	ExitCode int
}

func (e *Error) Error() string {
	if e.Hint == "" {
		return e.What + " failed: " + e.Detail
	}
	return e.What + " failed: " + e.Detail + " (" + e.Hint + ")"
}

func IsFake() bool {
	return os.Getenv(FakeEnv) == "1"
}

func New(cfg *config.Config) (Remote, error) {
	if IsFake() {
		bash, err := FindBash()
		if err != nil {
			return nil, err
		}
		return &fake{host: cfg.Host, root: filepath.ToSlash(cfg.RemotePath), bash: bash}, nil
	}
	sshPath, err := FindSSH(cfg)
	if err != nil {
		return nil, err
	}
	return &sshRemote{
		sshPath:  sshPath,
		host:     cfg.Host,
		user:     cfg.User,
		port:     cfg.Port,
		identity: cfg.IdentityFile,
		cfgFile:  cfg.RelFile(),
		root:     cfg.RemotePath,
	}, nil
}

type sshRemote struct {
	sshPath  string
	host     string
	user     string
	port     int
	identity string
	cfgFile  string
	root     string
}

func (s *sshRemote) Run(ctx context.Context, script string, stdin io.Reader, stdout, stderr io.Writer) error {
	args := s.args(script)
	err := runCmd(ctx, s.sshPath, args, stdin, stdout, stderr, "ssh to "+s.host)
	var te *Error
	if errors.As(err, &te) {
		te.Hint = fmt.Sprintf(`check "host" in %s or run: ssh %s`, s.cfgFile, s.host)
	}
	return err
}

func (s *sshRemote) Describe() string {
	return DescribeRemote(s.host, s.root)
}

// DescribeRemote is the one text form of a remote folder. Every output uses it, so the separators match on Windows.
func DescribeRemote(host, root string) string {
	return host + ":" + filepath.ToSlash(root)
}

func (s *sshRemote) Path() string {
	return s.root
}

func (s *sshRemote) SSHPath() string {
	return s.sshPath
}

type fake struct {
	host string
	root string
	bash string
}

func (f *fake) Run(ctx context.Context, script string, stdin io.Reader, stdout, stderr io.Writer) error {
	return runCmd(ctx, f.bash, []string{"-c", script}, stdin, stdout, stderr, "fake remote for "+f.host)
}

func (f *fake) Describe() string {
	return DescribeRemote(f.host, f.root)
}

func (f *fake) Path() string {
	return f.root
}

func (f *fake) SSHPath() string {
	return ""
}

func runCmd(ctx context.Context, prog string, args []string, stdin io.Reader, stdout, stderr io.Writer, what string) error {
	if stderr == nil {
		stderr = io.Discard
	}
	var errText capBuffer
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.WaitDelay = 3 * time.Second
	detach(cmd)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	if f, ok := stderr.(*os.File); ok {
		cmd.Stderr = f
	} else {
		cmd.Stderr = io.MultiWriter(stderr, &errText)
	}
	err := cmd.Run()
	if err == nil {
		return nil
	}
	detail := firstLine(plainText(errText.String()))
	code := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
		if detail == "" {
			detail = fmt.Sprintf("exit code %d", code)
		}
	} else if detail == "" {
		detail = err.Error()
	}
	return &Error{What: what, Detail: detail, ExitCode: code}
}

// capBuffer keeps the first 8 KB of stderr: enough for the error text, never a long record list.
type capBuffer struct {
	buf bytes.Buffer
}

const capLimit = 8 << 10

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := capLimit - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (c *capBuffer) String() string {
	return c.buf.String()
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// ShellQuote is the only place where text is quoted for the remote shell.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func FindSSH(cfg *config.Config) (string, error) {
	if cfg.SSHPath != "" {
		if !isFile(cfg.SSHPath) {
			return "", fmt.Errorf(`"sshPath" is %q, which does not exist`, cfg.SSHPath)
		}
		return cfg.SSHPath, nil
	}
	if runtime.GOOS == "windows" {
		for _, root := range gitRoots() {
			if p := filepath.Join(root, "usr", "bin", "ssh.exe"); isFile(p) {
				return p, nil
			}
		}
		if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
			if p := filepath.Join(sysRoot, "System32", "OpenSSH", "ssh.exe"); isFile(p) {
				return p, nil
			}
		}
	}
	if p, err := exec.LookPath("ssh"); err == nil {
		return p, nil
	}
	return "", errors.New(`ssh not found: install Git for Windows or Windows OpenSSH, or set "sshPath" in the config`)
}

// On Windows the bash in System32 is the WSL launcher, so Git's bash comes first.
func FindBash() (string, error) {
	if runtime.GOOS == "windows" {
		for _, root := range gitRoots() {
			for _, rel := range []string{filepath.Join("bin", "bash.exe"), filepath.Join("usr", "bin", "bash.exe")} {
				if p := filepath.Join(root, rel); isFile(p) {
					return p, nil
				}
			}
		}
	}
	p, err := exec.LookPath("bash")
	if err != nil {
		return "", errors.New("bash not found: install Git for Windows (the fake remote runs bash)")
	}
	return p, nil
}

func gitRoots() []string {
	var roots []string
	if p, err := exec.LookPath("git"); err == nil {
		dir := filepath.Dir(p)
		if base := strings.ToLower(filepath.Base(dir)); base == "cmd" || base == "bin" {
			dir = filepath.Dir(dir)
		}
		roots = append(roots, dir)
	}
	for _, env := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
		if v := os.Getenv(env); v != "" {
			roots = append(roots, filepath.Join(v, "Git"))
		}
	}
	return roots
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// args are the ssh arguments for one script. The keep-alive options end a silent dead connection within 45 s.
func (s *sshRemote) args(script string) []string {
	args := []string{"-o", "BatchMode=yes", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=15"}
	if s.port != 0 {
		args = append(args, "-p", strconv.Itoa(s.port))
	}
	if s.identity != "" {
		args = append(args, "-i", s.identity)
	}
	if s.user != "" {
		args = append(args, "-l", s.user)
	}
	return append(args, s.host, "bash -c "+ShellQuote(script))
}

// GitTool is the path of a tool in Git for Windows (usr\bin, such as stty.exe); "" when there is none.
func GitTool(name string) string {
	if runtime.GOOS == "windows" {
		for _, root := range gitRoots() {
			if p := filepath.Join(root, "usr", "bin", name); isFile(p) {
				return p
			}
		}
	}
	return ""
}
