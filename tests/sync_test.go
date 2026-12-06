package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"sftpx/internal/config"
	"sftpx/internal/transport"
	"sftpx/internal/xfer"
)

// runIn runs the binary with stdin text. tty sets SFTPX_TEST_TTY=1, which makes stdin count as a terminal.
func runIn(t *testing.T, s sandbox, dir, stdin string, tty bool, args ...string) result {
	t.Helper()
	cmd := exec.Command(binPath, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SFTPX_FAKE_REMOTE=") && !strings.HasPrefix(kv, "SFTPX_TEST_TTY=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+s.home, "USERPROFILE="+s.home, "SFTPX_FAKE_REMOTE=1")
	if tty {
		cmd.Env = append(cmd.Env, "SFTPX_TEST_TTY=1")
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return result{out: out.String(), err: errb.String(), code: code}
}

// tree returns every file below root (except .sftpx) as path -> content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".sftpx" {
				return filepath.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mtimeOf(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime().Unix()
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func expectCode(t *testing.T, r result, code int) {
	t.Helper()
	if r.code != code {
		t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", r.code, code, r.out, r.err)
	}
}

func TestUpStreamIntoEmptyRemote(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "app", "a.txt"), "alpha", 1700000000)
	putFile(t, filepath.Join(s.proj, "app", "b.txt"), "bravo", 1700000100)
	putFile(t, filepath.Join(s.proj, "app", "sub", "c.txt"), "charlie", 1700000200)

	r := s.run(t, s.proj, "up")
	expectCode(t, r, 0)
	for _, want := range []string{"starting: upload 3 file(s)", "stream mode", "done: upload 3 file(s)"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.out)
		}
	}
	if got, want := tree(t, s.remote), tree(t, s.proj); !reflect.DeepEqual(got, want) {
		t.Errorf("remote tree %v, want %v", got, want)
	}
	if m := mtimeOf(t, filepath.Join(s.remote, "app", "a.txt")); m != 1700000000 {
		t.Errorf("remote mtime %d, want the local one", m)
	}
}

func TestUpCompareModeMix(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "new.txt"), "new", base)
	putFile(t, filepath.Join(s.proj, "same.txt"), "same", base)
	putFile(t, filepath.Join(s.remote, "same.txt"), "same", base)
	putFile(t, filepath.Join(s.proj, "localnewer.txt"), "local", base+100)
	putFile(t, filepath.Join(s.remote, "localnewer.txt"), "old", base)
	putFile(t, filepath.Join(s.proj, "remotenewer.txt"), "local", base)
	putFile(t, filepath.Join(s.remote, "remotenewer.txt"), "remote!", base+100)
	putFile(t, filepath.Join(s.proj, "size.txt"), "abc", base)
	putFile(t, filepath.Join(s.remote, "size.txt"), "abcdef", base)

	r := s.run(t, s.proj, "up", "-y")
	expectCode(t, r, 0)
	if !strings.Contains(r.out, "skip") || !strings.Contains(r.out, "remotenewer.txt") {
		t.Errorf("plan does not show the skipped file:\n%s", r.out)
	}
	remote := tree(t, s.remote)
	if remote["localnewer.txt"] != "local" || remote["size.txt"] != "abc" || remote["new.txt"] != "new" {
		t.Errorf("remote after up: %v", remote)
	}
	if remote["remotenewer.txt"] != "remote!" {
		t.Errorf("remote newer file was changed: %q", remote["remotenewer.txt"])
	}
	if !strings.Contains(r.out, "done: upload 3 file(s)") {
		t.Errorf("end line: %s", r.out)
	}
	d := s.run(t, s.proj, "diff")
	if !strings.Contains(d.out, "remote newer") || strings.Contains(d.out, "local newer") {
		t.Errorf("diff after up:\n%s", d.out)
	}
}

func TestUpOfUnchangedFileIsNothingToDo(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "same", 1700000000)
	putFile(t, filepath.Join(s.remote, "a.txt"), "same", 1700000000)
	putFile(t, filepath.Join(s.proj, "b.txt"), "x", 1700000000)
	putFile(t, filepath.Join(s.remote, "b.txt"), "x", 1700000000)

	r := s.run(t, s.proj, "up", "a.txt")
	expectCode(t, r, 0)
	if !strings.Contains(r.out, "done: nothing to up, all files are the same") {
		t.Errorf("stdout: %s", r.out)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)
	putFile(t, filepath.Join(s.remote, "keep.txt"), "keep", 1700000000)

	r := s.run(t, s.proj, "up", "-n")
	expectCode(t, r, 0)
	if !strings.Contains(r.out, "plan: upload to") || strings.Contains(r.out, "starting:") {
		t.Errorf("dry run output: %s", r.out)
	}
	if _, err := os.Stat(filepath.Join(s.remote, "a.txt")); err == nil {
		t.Errorf("dry run sent a file")
	}
	if _, err := os.Stat(filepath.Join(s.proj, ".sftpx", "manifest")); err == nil {
		t.Errorf("dry run wrote a manifest")
	}
}

func TestDeleteRefusedWithoutTerminal(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)
	putFile(t, filepath.Join(s.remote, "extra.txt"), "extra", 1700000000)

	r := s.runWith(t, s.proj, true, "up", "--delete")
	expectCode(t, r, 2)
	if !strings.Contains(r.err, "refused without a terminal") {
		t.Errorf("stderr: %s", r.err)
	}
	if _, err := os.Stat(filepath.Join(s.remote, "extra.txt")); err != nil {
		t.Errorf("file was deleted: %v", err)
	}
}

func TestNeedsConfirmationWithoutYes(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)
	putFile(t, filepath.Join(s.remote, "keep.txt"), "keep", 1700000000)

	r := runIn(t, s, s.proj, "", false, "up", "--json")
	expectCode(t, r, 2)
	if !strings.Contains(r.err, "needs confirmation: add -y") {
		t.Errorf("stderr: %s", r.err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(r.out), &doc); err != nil || doc["status"] != "needs-confirmation" {
		t.Errorf("json: %v %s", err, r.out)
	}
	if _, err := os.Stat(filepath.Join(s.remote, "a.txt")); err == nil {
		t.Errorf("file was sent without confirmation")
	}
}

func TestTerminalAnswers(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)
	putFile(t, filepath.Join(s.remote, "extra.txt"), "extra", 1700000000)

	no := runIn(t, s, s.proj, "n\n", true, "up", "--delete")
	expectCode(t, no, 0)
	if !strings.Contains(no.out, "cancelled, nothing was sent") {
		t.Errorf("stdout: %s", no.out)
	}
	if _, err := os.Stat(filepath.Join(s.remote, "a.txt")); err == nil {
		t.Errorf("answer n still sent a file")
	}

	yes := runIn(t, s, s.proj, "yes\n", true, "up", "--delete")
	expectCode(t, yes, 0)
	if _, err := os.Stat(filepath.Join(s.remote, "extra.txt")); err == nil {
		t.Errorf("answer yes did not delete the extra file")
	}
	if got := tree(t, s.remote); got["a.txt"] != "alpha" {
		t.Errorf("remote after yes: %v", got)
	}
}

func TestOddFileNamesRoundTrip(t *testing.T) {
	odd := []struct {
		name      string
		windowsOK bool
	}{
		{"a b.txt", true}, {"it's.txt", true}, {`q"d.txt`, false}, {"$x.txt", true}, {"a[1].txt", true},
		{"x`y`.txt", true}, {"ü-日本.txt", true}, {"-dash.txt", true}, {"$(touch pwned).txt", true},
		{"tab\tname.txt", false}, {"nl\nname.txt", false},
	}
	s := newSandbox(t)
	s.initProject(t)
	var names []string
	put := func(rel string, i int) {
		names = append(names, rel)
		putFile(t, filepath.Join(s.proj, filepath.FromSlash(rel)), strings.Repeat("v", i+1), 1700000000+int64(i))
	}
	for i, o := range odd {
		if runtime.GOOS == "windows" && !o.windowsOK {
			continue
		}
		put("odd/"+o.name, i)
	}
	// Top-level names: the transfer list then starts with "-" (no folder in front of it).
	for i, n := range []string{"--help", "-dash.txt"} {
		put(n, len(odd)+i)
	}
	before := tree(t, s.proj)

	r := s.run(t, s.proj, "up")
	expectCode(t, r, 0)
	if got := tree(t, s.remote); !reflect.DeepEqual(got, before) {
		t.Fatalf("remote tree differs after up:\n%v\nwant\n%v", got, before)
	}

	for _, n := range names {
		if err := os.Remove(filepath.Join(s.proj, filepath.FromSlash(n))); err != nil {
			t.Fatal(err)
		}
	}
	d := s.run(t, s.proj, "down")
	expectCode(t, d, 0)
	if got := tree(t, s.proj); !reflect.DeepEqual(got, before) {
		t.Fatalf("local tree differs after down:\n%v\nwant\n%v", got, before)
	}
	for _, dir := range []string{s.remote, s.proj, filepath.Dir(s.proj)} {
		if m, _ := filepath.Glob(filepath.Join(dir, "pwned*")); len(m) > 0 {
			t.Errorf("command injection: %v", m)
		}
	}
}

func TestIgnoredFilesNeverSent(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)
	putFile(t, filepath.Join(s.proj, "debug.log"), "log", 1700000000)
	putFile(t, filepath.Join(s.proj, "node_modules", "x.js"), "x", 1700000000)

	expectCode(t, s.run(t, s.proj, "up"), 0)
	got := tree(t, s.remote)
	if len(got) != 1 || got["a.txt"] != "alpha" {
		t.Errorf("remote holds %v, want only a.txt", got)
	}
}

func TestPathOutsideProjectExitsTwo(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	expectCode(t, s.run(t, s.proj, "up", "../elsewhere"), 2)
	expectCode(t, s.run(t, s.proj, "down", ".git"), 2)
}

func TestManifestAfterUp(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)

	expectCode(t, s.run(t, s.proj, "up"), 0)
	manifest := readText(t, filepath.Join(s.proj, ".sftpx", "manifest"))
	if !strings.Contains(manifest, "5\t1700000000\ta.txt\n") {
		t.Errorf("manifest: %q", manifest)
	}
}

func TestUpIntoMissingRemoteCreatesIt(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)
	if err := os.RemoveAll(s.remote); err != nil {
		t.Fatal(err)
	}
	expectCode(t, s.run(t, s.proj, "up"), 0)
	if got := tree(t, s.remote); got["a.txt"] != "alpha" {
		t.Errorf("remote: %v", got)
	}
}

func TestDownMissingRemoteFails(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	if err := os.RemoveAll(s.remote); err != nil {
		t.Fatal(err)
	}
	r := s.run(t, s.proj, "down")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "remote folder does not exist") {
		t.Errorf("stderr: %s", r.err)
	}
}

func TestDownStreamIntoEmptyLocal(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.remote, "app", "a.txt"), "alpha", 1700000000)
	putFile(t, filepath.Join(s.remote, "b.txt"), "bravo", 1700000100)

	r := s.run(t, s.proj, "down")
	expectCode(t, r, 0)
	if !strings.Contains(r.out, "done: download 2 file(s)") {
		t.Errorf("stdout: %s", r.out)
	}
	if got := tree(t, s.proj); !reflect.DeepEqual(got, tree(t, s.remote)) {
		t.Errorf("local tree %v", got)
	}
	if m := mtimeOf(t, filepath.Join(s.proj, "b.txt")); m != 1700000100 {
		t.Errorf("local mtime %d", m)
	}
}

func TestConflictSkipsUntilForced(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "a.txt"), "one", base)
	expectCode(t, s.run(t, s.proj, "up"), 0)

	putFile(t, filepath.Join(s.remote, "a.txt"), "twelve", base+5)
	putFile(t, filepath.Join(s.proj, "a.txt"), "uno", base+100)

	skip := s.runWith(t, s.proj, true, "up", "-y")
	expectCode(t, skip, 0)
	if !strings.Contains(skip.out, "nothing to up") || !strings.Contains(skip.out, "1 file(s) skipped") {
		t.Errorf("stdout: %s", skip.out)
	}
	if got := tree(t, s.remote); got["a.txt"] != "twelve" {
		t.Errorf("conflicting file was overwritten: %q", got["a.txt"])
	}

	os.WriteFile(filepath.Join(s.proj, ".sftpx", "conflicts"), []byte("2026-01-01T00:00:00Z a.txt\n"), 0o644)
	force := s.runWith(t, s.proj, true, "up", "-f", "-y", "a.txt")
	expectCode(t, force, 0)
	if got := tree(t, s.remote); got["a.txt"] != "uno" {
		t.Errorf("forced file not sent: %q", got["a.txt"])
	}
	if _, err := os.Stat(filepath.Join(s.proj, ".sftpx", "conflicts")); err == nil {
		t.Errorf("conflicts file was not cleared")
	}
}

func TestEmptySourceGuard(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.remote, "a.txt"), "alpha", 1700000000)

	r := s.runWith(t, s.proj, true, "up", "--delete", "-y")
	expectCode(t, r, 2)
	if !strings.Contains(r.err, "refusing") {
		t.Errorf("stderr: %s", r.err)
	}
	if _, err := os.Stat(filepath.Join(s.remote, "a.txt")); err != nil {
		t.Errorf("guard let the delete through: %v", err)
	}
}

// needUnixUser skips the tests that need Unix permission bits and a user other than root. The
// permission pass of scripts/build.sh runs them as an unprivileged user.
func needUnixUser(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root; the permission pass of scripts/build.sh runs this as another user")
	}
}

func setMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestUpForceOverwritesNewerRemoteFile(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "a.txt"), "local", base)
	putFile(t, filepath.Join(s.remote, "a.txt"), "remote!", base+100)

	skip := s.run(t, s.proj, "up", "-y")
	expectCode(t, skip, 0)
	if !strings.Contains(skip.out, "skipped") {
		t.Errorf("stdout: %s", skip.out)
	}
	if got := tree(t, s.remote); got["a.txt"] != "remote!" {
		t.Fatalf("newer remote file changed without -f: %q", got["a.txt"])
	}

	force := s.run(t, s.proj, "up", "-f", "-y")
	expectCode(t, force, 0)
	if !strings.Contains(force.out, "overwrites remote newer") {
		t.Errorf("plan: %s", force.out)
	}
	if got := tree(t, s.remote); got["a.txt"] != "local" {
		t.Errorf("-f did not overwrite: %q", got["a.txt"])
	}
}

func TestUpAllOverwritesExistingFiles(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "a.txt"), "local", base)
	putFile(t, filepath.Join(s.remote, "a.txt"), "remote!", base+100)

	refused := s.run(t, s.proj, "up", "--all")
	expectCode(t, refused, 2)
	if !strings.Contains(refused.err, "refused without a terminal") {
		t.Errorf("stderr: %s", refused.err)
	}

	no := runIn(t, s, s.proj, "n\n", true, "up", "--all")
	expectCode(t, no, 0)
	if !strings.Contains(no.out, "cancelled, nothing was sent") {
		t.Errorf("stdout: %s", no.out)
	}
	if got := tree(t, s.remote); got["a.txt"] != "remote!" {
		t.Fatalf("answer n changed the remote file: %q", got["a.txt"])
	}

	yes := runIn(t, s, s.proj, "y\n", true, "up", "--all")
	expectCode(t, yes, 0)
	if got := tree(t, s.remote); got["a.txt"] != "local" {
		t.Errorf("--all did not overwrite: %q", got["a.txt"])
	}
}

func TestUpDeleteRemovesRemoteOnlyFilesAndFolders(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", base)
	putFile(t, filepath.Join(s.remote, "a.txt"), "alpha", base)
	putFile(t, filepath.Join(s.remote, "extra1.txt"), "x", base)
	putFile(t, filepath.Join(s.remote, "extra2.txt"), "y", base)
	putFile(t, filepath.Join(s.remote, "extra", "one.txt"), "z", base)
	putFile(t, filepath.Join(s.remote, "stash", "debug.log"), "log", base)

	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	if got := tree(t, s.remote); got["extra1.txt"] == "" {
		t.Fatalf("up without --delete removed a file: %v", got)
	}

	expectCode(t, s.run(t, s.proj, "up", "--all", "--delete"), 2)
	noYes := s.run(t, s.proj, "up", "--delete")
	expectCode(t, noYes, 2)
	if !strings.Contains(noYes.err, "refused without a terminal") {
		t.Errorf("stderr: %s", noYes.err)
	}

	question := runIn(t, s, s.proj, "n\n", true, "up", "--delete")
	expectCode(t, question, 0)
	if !strings.Contains(question.err, "DELETE 3 file(s)") {
		t.Errorf("question: %s", question.err)
	}
	if got := tree(t, s.remote); got["extra1.txt"] == "" {
		t.Fatalf("answer n deleted files: %v", got)
	}

	expectCode(t, s.run(t, s.proj, "up", "--delete", "-y"), 0)
	got := tree(t, s.remote)
	for _, gone := range []string{"extra1.txt", "extra2.txt", "extra/one.txt"} {
		if _, ok := got[gone]; ok {
			t.Errorf("%s was not deleted", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(s.remote, "extra")); err == nil {
		t.Errorf("emptied folder extra was not removed")
	}
	if got["stash/debug.log"] != "log" {
		t.Errorf("remote-only folder with an ignored file was removed or changed: %v", got)
	}
}

func TestUpPermissionsKeepExistingModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits are not set on Windows")
	}
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "a.txt"), "new content", base)
	putFile(t, filepath.Join(s.remote, "a.txt"), "old", base-100)
	setMode(t, filepath.Join(s.remote, "a.txt"), 0o755)
	putFile(t, filepath.Join(s.proj, "b.txt"), "bee", base)
	putFile(t, filepath.Join(s.remote, "b.txt"), "b", base-100)
	setMode(t, filepath.Join(s.remote, "b.txt"), 0o600)

	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	if got := modeOf(t, filepath.Join(s.remote, "a.txt")); got != 0o755 {
		t.Errorf("a.txt mode %o, want 755", got)
	}
	if got := modeOf(t, filepath.Join(s.remote, "b.txt")); got != 0o600 {
		t.Errorf("b.txt mode %o, want 600", got)
	}
	if got := tree(t, s.remote); got["a.txt"] != "new content" {
		t.Errorf("content: %q", got["a.txt"])
	}
	if m := mtimeOf(t, filepath.Join(s.remote, "a.txt")); m != base {
		t.Errorf("remote mtime %d, want %d", m, base)
	}
}

func TestUpPermissionsNewFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits are not set on Windows")
	}
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "tool.sh"), "#!/bin/sh\necho hi\n", base)
	putFile(t, filepath.Join(s.proj, "plain.txt"), "p", base)
	putFile(t, filepath.Join(s.proj, "app", "inner.txt"), "i", base)

	expectCode(t, s.run(t, s.proj, "up"), 0)
	checkModes := func(files map[string]os.FileMode) {
		t.Helper()
		for name, want := range files {
			if got := modeOf(t, filepath.Join(s.remote, name)); got != want {
				t.Errorf("%s mode %o, want %o", name, got, want)
			}
		}
	}
	checkModes(map[string]os.FileMode{"tool.sh": 0o755, "plain.txt": 0o644, "app": 0o755, "app/inner.txt": 0o644})

	cfgPath := filepath.Join(s.proj, ".sftpx", "config.json")
	var cfg map[string]any
	if err := json.Unmarshal([]byte(readText(t, cfgPath)), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["fileMode"], cfg["dirMode"] = "600", "700"
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(s.proj, "secret.txt"), "s", base)
	putFile(t, filepath.Join(s.proj, "vault", "v.txt"), "v", base)
	putFile(t, filepath.Join(s.proj, "hook.sh"), "#!/bin/sh\n", base)
	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	checkModes(map[string]os.FileMode{"secret.txt": 0o600, "vault": 0o700, "vault/v.txt": 0o600, "hook.sh": 0o755})
}

func TestUpNotWritableWarnsAndSendsTheRest(t *testing.T) {
	needUnixUser(t)
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.remote, "locked.txt"), "old", base)
	setMode(t, filepath.Join(s.remote, "locked.txt"), 0o444)
	putFile(t, filepath.Join(s.proj, "locked.txt"), "new", base+100)
	putFile(t, filepath.Join(s.proj, "ok.txt"), "fine", base)
	putFile(t, filepath.Join(s.remote, "ro", "old.txt"), "old", base)
	setMode(t, filepath.Join(s.remote, "ro"), 0o555)
	t.Cleanup(func() { os.Chmod(filepath.Join(s.remote, "ro"), 0o755) })
	putFile(t, filepath.Join(s.proj, "ro", "new.txt"), "new", base)

	plan := s.run(t, s.proj, "up", "-n")
	expectCode(t, plan, 0)
	if !strings.Contains(plan.out, "not writable: locked.txt") || !strings.Contains(plan.out, "not writable: ro/new.txt") {
		t.Errorf("plan lacks the warnings:\n%s", plan.out)
	}

	r := s.run(t, s.proj, "up", "-y")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "! PERMISSION locked.txt") || !strings.Contains(r.err, "failed:") {
		t.Errorf("stderr: %s", r.err)
	}
	got := tree(t, s.remote)
	if got["locked.txt"] != "old" || got["ok.txt"] != "fine" || got["ro/new.txt"] != "" {
		t.Errorf("remote after up: %v", got)
	}

	doc := s.runWith(t, s.proj, true, "up", "-y", "--json")
	expectCode(t, doc, 1)
	var parsed struct {
		Result struct {
			Failed []struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"failed"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(doc.out), &parsed); err != nil {
		t.Fatalf("json: %v\n%s", err, doc.out)
	}
	if len(parsed.Result.Failed) == 0 || parsed.Result.Failed[0].Kind != "permission" {
		t.Errorf("result.failed: %+v", parsed.Result.Failed)
	}
}

func TestUpNotWritableRootInStreamMode(t *testing.T) {
	needUnixUser(t)
	s := newSandbox(t)
	s.initProject(t)
	setMode(t, s.remote, 0o555)
	t.Cleanup(func() { os.Chmod(s.remote, 0o755) })
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)

	r := s.run(t, s.proj, "up")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "! PERMISSION a.txt") {
		t.Errorf("stderr: %s", r.err)
	}
	if _, err := os.Stat(filepath.Join(s.remote, "a.txt")); err == nil {
		t.Errorf("file arrived in a read-only folder")
	}
}

// TestUpForeignOwner needs the fixture of scripts/build.sh: a folder owned by this user holding f.txt
// (owner 65533, group 65534, mode 664, size 5, mtime 1000000000).
func TestUpForeignOwner(t *testing.T) {
	fixture := os.Getenv("SFTPX_FOREIGN_FIXTURE")
	if fixture == "" {
		t.Skip("SFTPX_FOREIGN_FIXTURE is not set (the permission pass of scripts/build.sh sets it)")
	}
	needUnixUser(t)
	s := newSandbox(t)
	if r := s.run(t, s.proj, "init", "--host", "srv", "--remote-path", fixture); r.code != 0 {
		t.Fatalf("init failed: %s", r.err)
	}
	putFile(t, filepath.Join(s.proj, "f.txt"), "newer", 1700000000)

	r := s.run(t, s.proj, "up", "-y")
	expectCode(t, r, 0)
	if !strings.Contains(r.err, "! NOTE f.txt  content arrived, but the server mtime could not be set") {
		t.Errorf("stderr: %s", r.err)
	}
	if got := readText(t, filepath.Join(fixture, "f.txt")); got != "newer" {
		t.Errorf("server content %q", got)
	}
	if manifest := readText(t, filepath.Join(s.proj, ".sftpx", "manifest")); !strings.Contains(manifest, "5\t1000000000\tf.txt\n") {
		t.Errorf("manifest does not hold the server's real mtime: %q", manifest)
	}
}

func TestDownTwoPathArguments(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.remote, "app", "a.txt"), "alpha", base)
	putFile(t, filepath.Join(s.remote, "app", "sub", "b.txt"), "bravo", base)
	putFile(t, filepath.Join(s.remote, "single.txt"), "one", base)
	putFile(t, filepath.Join(s.remote, "other.txt"), "other", base)

	r := s.run(t, s.proj, "down", "app", "single.txt")
	expectCode(t, r, 0)
	got := tree(t, s.proj)
	want := map[string]string{"app/a.txt": "alpha", "app/sub/b.txt": "bravo", "single.txt": "one"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("local tree %v, want %v", got, want)
	}
	if m := mtimeOf(t, filepath.Join(s.proj, "single.txt")); m != base {
		t.Errorf("local mtime %d, want %d", m, base)
	}
}

func TestDownCompareModeRules(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.remote, "changed.txt"), "remote", base)
	putFile(t, filepath.Join(s.proj, "changed.txt"), "local!", base+100)
	putFile(t, filepath.Join(s.remote, "new.txt"), "fresh", base)
	putFile(t, filepath.Join(s.proj, "mine.txt"), "mine", base)
	putFile(t, filepath.Join(s.proj, "debug.log"), "log", base)

	expectCode(t, s.run(t, s.proj, "down", "-y"), 0)
	got := tree(t, s.proj)
	if got["changed.txt"] != "local!" {
		t.Errorf("local newer file was overwritten without -f: %q", got["changed.txt"])
	}
	if got["new.txt"] != "fresh" {
		t.Errorf("remote-only file did not arrive: %v", got)
	}

	expectCode(t, s.run(t, s.proj, "down", "-f", "-y"), 0)
	if got := tree(t, s.proj); got["changed.txt"] != "remote" {
		t.Errorf("-f did not overwrite: %q", got["changed.txt"])
	}

	expectCode(t, s.run(t, s.proj, "down", "--delete", "-y"), 0)
	got = tree(t, s.proj)
	if _, ok := got["mine.txt"]; ok {
		t.Errorf("--delete kept a local-only file: %v", got)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "debug.log")); err != nil {
		t.Errorf("--delete removed an ignored file: %v", err)
	}
}

func TestDownUnreadableFileWarns(t *testing.T) {
	needUnixUser(t)
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.remote, "secret.txt"), "s", base)
	setMode(t, filepath.Join(s.remote, "secret.txt"), 0o000)
	putFile(t, filepath.Join(s.remote, "open.txt"), "o", base)

	r := s.run(t, s.proj, "down")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "! PERMISSION secret.txt  cannot read") {
		t.Errorf("stderr: %s", r.err)
	}
	if got := tree(t, s.proj); got["open.txt"] != "o" {
		t.Errorf("other file did not arrive: %v", got)
	}
}

func TestUpJSONDocuments(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", base)
	putFile(t, filepath.Join(s.proj, "b.txt"), "bravo", base)
	putFile(t, filepath.Join(s.remote, "keep.txt"), "keep", base)

	type jsonDoc struct {
		Status string `json:"status"`
		DryRun bool   `json:"dryRun"`
		Plan   struct {
			Send []struct {
				Path string `json:"path"`
			} `json:"send"`
		} `json:"plan"`
		Result map[string]any `json:"result"`
	}
	dry := s.run(t, s.proj, "up", "-n", "--json")
	expectCode(t, dry, 0)
	var d jsonDoc
	if err := json.Unmarshal([]byte(dry.out), &d); err != nil {
		t.Fatalf("dry run json: %v\n%s", err, dry.out)
	}
	var sent []string
	for _, it := range d.Plan.Send {
		sent = append(sent, it.Path)
	}
	if !reflect.DeepEqual(sent, []string{"a.txt", "b.txt"}) || !d.DryRun || d.Result != nil {
		t.Errorf("dry run document: %+v", d)
	}

	yes := s.run(t, s.proj, "up", "-y", "--json")
	expectCode(t, yes, 0)
	var y jsonDoc
	if err := json.Unmarshal([]byte(yes.out), &y); err != nil {
		t.Fatalf("json: %v\n%s", err, yes.out)
	}
	if y.Status != "done" || y.Result == nil || y.Result["sent"] != float64(2) {
		t.Errorf("result document: %+v", y)
	}
	if strings.Contains(yes.out, "starting:") || strings.Contains(yes.out, "done:") {
		t.Errorf("stdout holds more than the document: %s", yes.out)
	}
}

func TestUpTildeInRemotePath(t *testing.T) {
	s := newSandbox(t)
	if r := s.run(t, s.proj, "init", "--host", "srv", "--remote-path", "~/sftpx-e2e-xyz"); r.code != 0 {
		t.Fatalf("init failed: %s", r.err)
	}
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)
	expectCode(t, s.run(t, s.proj, "up"), 0)
	remote := filepath.Join(s.home, "sftpx-e2e-xyz")
	if got := tree(t, remote); got["a.txt"] != "alpha" {
		t.Errorf("remote under HOME: %v", got)
	}
	expectCode(t, s.run(t, s.proj, "ls"), 0)
}

func TestUpLargeFileProgressInPipe(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "big.bin"), strings.Repeat("x", 20<<20), 1700000000)

	r := s.run(t, s.proj, "up")
	expectCode(t, r, 0)
	if strings.Contains(r.out, "\r") {
		t.Errorf("progress wrote carriage returns into a pipe")
	}
	if n := strings.Count(r.out, "sent big.bin"); n != 1 {
		t.Errorf("%d sent lines, want 1:\n%s", n, r.out)
	}
	if !strings.Contains(r.out, "20.0 MB") {
		t.Errorf("end line lacks the size:\n%s", r.out)
	}
}

func TestUploadCancelledIsInterrupted(t *testing.T) {
	s := newSandbox(t)
	t.Setenv(transport.FakeEnv, "1")
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", 1700000000)
	rem, err := transport.New(&config.Config{Host: "srv", RemotePath: s.remote})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	plan := xfer.Plan{Mode: "stream", FileMode: "644", DirMode: "755",
		Send: []xfer.Item{{Path: "a.txt", Size: 5, Mtime: 1700000000, Reason: "new"}}}
	res, err := xfer.Upload(ctx, rem, s.proj, plan, xfer.Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Interrupted {
		t.Errorf("cancelled upload is not Interrupted: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(s.remote, "a.txt")); err == nil {
		t.Errorf("file arrived after the cancel")
	}
}

func TestUpAndDownAreIdempotent(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.proj, "a.txt"), "alpha", base)
	putFile(t, filepath.Join(s.proj, "sub", "b.txt"), "bravo", base)

	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	expectCode(t, s.run(t, s.proj, "diff"), 0)
	again := s.run(t, s.proj, "up", "-y")
	expectCode(t, again, 0)
	if !strings.Contains(again.out, "nothing to up") {
		t.Errorf("second up: %s", again.out)
	}

	expectCode(t, s.run(t, s.proj, "down", "-y"), 0)
	expectCode(t, s.run(t, s.proj, "diff"), 0)
	again = s.run(t, s.proj, "down", "-y")
	expectCode(t, again, 0)
	if !strings.Contains(again.out, "nothing to down") {
		t.Errorf("second down: %s", again.out)
	}
}
