package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDefaults(t *testing.T) {
	root := t.TempDir()
	cfgPath := filepath.Join(root, ".sftpx", "config.json")
	writeFile(t, cfgPath, `{"host": "srv", "remotePath": "/var/www/p"}`)
	cfg, dir, file, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if dir != root || file != cfgPath {
		t.Errorf("dir %q file %q", dir, file)
	}
	if cfg.MtimeToleranceSec != 2 || cfg.FileMode != "644" || cfg.DirMode != "755" {
		t.Errorf("defaults not applied: %+v", cfg)
	}
	if cfg.Watch != Defaults().Watch {
		t.Errorf("watch defaults = %+v", cfg.Watch)
	}
	if cfg.Name != filepath.Base(root) {
		t.Errorf("name = %q", cfg.Name)
	}
}

func TestPartialWatch(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".sftpx", "config.json"), `{"host":"a","remotePath":"/b","watch":{"mode":"poll","deleteMax":5}}`)
	cfg, _, _, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	w := cfg.Watch
	if w.Mode != "poll" || w.DeleteMax != 5 || w.Fallback != "poll" || !w.Create || w.QuietMs != 2000 {
		t.Errorf("partial watch = %+v", w)
	}
}

func TestAliases(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".sftpx", "config.json"), `{"host":"a","remotePath":"/b","username":"alex","privateKeyPath":"/keys/id"}`)
	cfg, _, _, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.User != "alex" || cfg.IdentityFile != "/keys/id" {
		t.Errorf("user %q identityFile %q", cfg.User, cfg.IdentityFile)
	}
}

func TestVSCodeFallbackWithComments(t *testing.T) {
	root := t.TempDir()
	vs := filepath.Join(root, ".vscode", "sftp.json")
	writeFile(t, vs, `// vscode file
{
  /* block comment */
  "host": "srv", // "quoted" comment
  "remotePath": "/home/x//y",
  "username": "alex",
  "ignore": ["a/"],
  "uploadOnSave": true
}`)
	cfg, dir, file, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if file != vs || dir != root {
		t.Errorf("file %q dir %q", file, dir)
	}
	if cfg.Host != "srv" || cfg.RemotePath != "/home/x//y" || cfg.User != "alex" {
		t.Errorf("got %+v", cfg)
	}
	if len(cfg.Ignore) != 1 || cfg.Ignore[0] != "a/" {
		t.Errorf("ignore = %q", cfg.Ignore)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name, content, want string
	}{
		{"unknown key", `{"host":"a","remotePath":"/b","bogus":1}`, `unknown key "bogus"`},
		{"unknown watch key", `{"host":"a","remotePath":"/b","watch":{"nope":1}}`, `"watch.nope"`},
		{"missing host", `{"remotePath":"/b"}`, `"host" is required`},
		{"bad watch mode", `{"host":"a","remotePath":"/b","watch":{"mode":"fast"}}`, `"watch.mode" must be "events" or "poll", got "fast"`},
		{"bad port", `{"host":"a","remotePath":"/b","port":70000}`, `"port"`},
		{"bad file mode", `{"host":"a","remotePath":"/b","fileMode":"rw"}`, `"fileMode"`},
		{"wrong type", `{"host":"a","remotePath":"/b","port":"22"}`, `"port"`},
		{"broken json", `{"host":`, "not valid JSON"},
		{"empty remote path", `{"host":"a","remotePath":""}`, `"remotePath" is required`},
		{"relative remote path", `{"host":"a","remotePath":"project"}`, `"remotePath" must be an absolute path`},
		{"git bash rewritten path", `{"host":"a","remotePath":"C:/Program Files/Git/home/x"}`, `MSYS_NO_PATHCONV=1`},
		{"negative mtime tolerance", `{"host":"a","remotePath":"/b","mtimeToleranceSec":-1}`, `"mtimeToleranceSec" must be 0 or more`},
		{"negative port", `{"host":"a","remotePath":"/b","port":-1}`, `"port" must be 1 to 65535`},
		{"bad dir mode", `{"host":"a","remotePath":"/b","dirMode":"rwx"}`, `"dirMode"`},
		{"bad watch fallback", `{"host":"a","remotePath":"/b","watch":{"fallback":"x"}}`, `"watch.fallback" must be "poll" or "stop"`},
		{"zero watch deleteMax", `{"host":"a","remotePath":"/b","watch":{"deleteMax":0}}`, `"watch.deleteMax" must be more than 0`},
		{"zero watch quietMs", `{"host":"a","remotePath":"/b","watch":{"quietMs":0}}`, `"watch.quietMs" must be more than 0`},
		{"zero watch maxWaitMs", `{"host":"a","remotePath":"/b","watch":{"maxWaitMs":0}}`, `"watch.maxWaitMs" must be more than 0`},
		{"zero watch pollMs", `{"host":"a","remotePath":"/b","watch":{"pollMs":0}}`, `"watch.pollMs" must be more than 0`},
		{"zero watch probeMin", `{"host":"a","remotePath":"/b","watch":{"probeMin":0}}`, `"watch.probeMin" must be more than 0`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, ".sftpx", "config.json"), c.content)
			_, _, _, err := Load(root)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want it to contain %q", err, c.want)
			}
		})
	}
}

func TestLoadWalksUp(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".sftpx", "config.json"), `{"host":"a","remotePath":"/b"}`)
	sub := filepath.Join(root, "x", "y")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	_, dir, _, err := Load(sub)
	if err != nil {
		t.Fatal(err)
	}
	if dir != root {
		t.Errorf("project root = %q, want %q", dir, root)
	}
}

func TestLoadNoConfig(t *testing.T) {
	if _, _, _, err := Load(t.TempDir()); !errors.Is(err, ErrNoConfig) {
		t.Fatalf("error = %v, want ErrNoConfig", err)
	}
}

func TestWriteInit(t *testing.T) {
	root := t.TempDir()
	if err := WriteInit(root, InitOptions{Host: "srv", RemotePath: "/var/www/p"}); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "srv" || len(cfg.Ignore) != 2 {
		t.Errorf("got %+v", cfg)
	}
	gi, err := os.ReadFile(filepath.Join(root, ".sftpx", ".gitignore"))
	if err != nil || string(gi) != "*\n" {
		t.Errorf(".gitignore = %q, %v", gi, err)
	}
}

func TestWriteInitRejectsGitBashRewrittenRemotePath(t *testing.T) {
	bad := WriteInit(t.TempDir(), InitOptions{Host: "srv", RemotePath: "C:/Program Files/Git/home/x"})
	if bad == nil || !strings.Contains(bad.Error(), "MSYS_NO_PATHCONV=1") {
		t.Fatalf("error = %v, want the MSYS cause", bad)
	}
	root := t.TempDir()
	if err := WriteInit(root, InitOptions{Host: "srv", RemotePath: "//home/x"}); err != nil {
		t.Fatalf("a leading // must be accepted: %v", err)
	}
}

func TestWriteInitRejectsEmptyHost(t *testing.T) {
	if err := WriteInit(t.TempDir(), InitOptions{RemotePath: "/x"}); err == nil {
		t.Fatal("expected an error")
	}
}
