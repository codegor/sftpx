package tests

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// fixtureF is the server tree of design 13.3: root aaa/ (x.txt), app/, node_modules/ (ignored), README.md; app/ holds
// routes/ (3 files) and 120 files in all.
func fixtureF(t *testing.T) sandbox {
	t.Helper()
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.remote, "aaa", "x.txt"), "x", 1000)
	putFile(t, filepath.Join(s.remote, "README.md"), "readme", 1000)
	putFile(t, filepath.Join(s.remote, "node_modules", "pkg.js"), "x", 1000)
	for i := 0; i < 3; i++ {
		putFile(t, filepath.Join(s.remote, "app", "routes", fmt.Sprintf("r%d.php", i)), "route", 1000)
	}
	putFile(t, filepath.Join(s.remote, "app", "app.php"), "<?php", 1000)
	putFile(t, filepath.Join(s.remote, "app", "b.txt"), "b", 1000)
	for i := 0; i < 118; i++ {
		putFile(t, filepath.Join(s.remote, "app", fmt.Sprintf("f%03d.txt", i)), "f", 1000)
	}
	return s
}

// entryNamed finds an entry of a --json listing by its name.
func entryNamed(doc browseDoc, name string) (typ string, ignored, found bool) {
	for _, e := range doc.Entries {
		if e.Name == name {
			return e.Type, e.Ignored, true
		}
	}
	return "", false, false
}

// frames splits the picker's plain output into its frames (the lines after each "--- frame" marker).
func frames(out string) [][]string {
	var all [][]string
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if strings.HasPrefix(line, "--- frame ") {
			all = append(all, nil)
			continue
		}
		if len(all) > 0 {
			all[len(all)-1] = append(all[len(all)-1], line)
		}
	}
	return all
}

func lastFrame(t *testing.T, out string) string {
	t.Helper()
	all := frames(out)
	if len(all) == 0 {
		t.Fatalf("no frame in output: %q", out)
	}
	return strings.Join(all[len(all)-1], "\n")
}

// treeFiles lists the regular files below root, relative and sorted, without the .sftpx state folder.
func treeFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".sftpx" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func TestBrowseNestedPathForms(t *testing.T) {
	s := browseSetup(t)
	for _, args := range [][]string{{"browse", "app", "--json"}, {"browse", "app/", "--json"}, {"browse", "./app", "--json"}} {
		r := runIn(t, s, s.proj, "", false, args...)
		var doc browseDoc
		if r.code != 0 || json.Unmarshal([]byte(r.out), &doc) != nil {
			t.Fatalf("%v: exit %d, %s", args, r.code, r.err)
		}
		if doc.Path != "app" || len(doc.Entries) == 0 || doc.Entries[0].Path != "app/routes" {
			t.Errorf("%v: path %q, entries %+v", args, doc.Path, doc.Entries)
		}
	}
	inner := filepath.Join(s.proj, "app")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, s, inner, "", false, "browse", ".", "--json")
	var doc browseDoc
	if r.code != 0 || json.Unmarshal([]byte(r.out), &doc) != nil || doc.Path != "app" {
		t.Errorf("browse . inside proj/app: exit %d, path %q, %s", r.code, doc.Path, r.err)
	}
}

func TestBrowseOddNamesAreExact(t *testing.T) {
	s := browseSetup(t)
	names := []string{"a b", "it's", "$x", "a[1].txt", "a`b`", "ü-日本", "-dash", "$(touch pwned)"}
	if runtime.GOOS != "windows" {
		names = append(names, "tab\tname", "new\nline")
	}
	for _, n := range names {
		putFile(t, filepath.Join(s.remote, "app", n), "x", 1000)
	}
	r := runIn(t, s, s.proj, "", false, "browse", "app", "--json")
	var doc browseDoc
	if r.code != 0 || json.Unmarshal([]byte(r.out), &doc) != nil {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	got := map[string]bool{}
	for _, e := range doc.Entries {
		got[e.Name] = true
	}
	for _, n := range names {
		if !got[n] {
			t.Errorf("name %q missing from --json", n)
		}
	}
	if runtime.GOOS != "windows" {
		plain := runIn(t, s, s.proj, "", false, "browse", "app", "--plain")
		if strings.Contains(plain.out, "\t") || strings.Contains(plain.out, "new\nline") {
			t.Errorf("--plain shows a raw control character")
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(s.remote, "pwned*")); len(matches) > 0 {
		t.Errorf("a name ran a command on the server: %v", matches)
	}
	if matches, _ := filepath.Glob(filepath.Join(s.proj, "pwned*")); len(matches) > 0 {
		t.Errorf("a name ran a command locally: %v", matches)
	}
}

func TestBrowseFolderNamedLikeACommandWorksAsPath(t *testing.T) {
	s := browseSetup(t)
	if err := os.Mkdir(filepath.Join(s.remote, "$(touch pwned)"), 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(s.remote, "$(touch pwned)", "in.txt"), "x", 1000)
	r := runIn(t, s, s.proj, "", false, "browse", "$(touch pwned)", "--json")
	if r.code != 0 || !strings.Contains(r.out, "in.txt") {
		t.Fatalf("exit %d: %s %s", r.code, r.out, r.err)
	}
	if matches, _ := filepath.Glob(filepath.Join(s.remote, "pwned*")); len(matches) > 0 {
		t.Errorf("the folder name ran a command: %v", matches)
	}
}

func TestBrowseNotWritableAndUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root Unix user: permission bits are not enforced for root or on Windows")
	}
	s := browseSetup(t)
	ro := filepath.Join(s.remote, "rofolder")
	putFile(t, filepath.Join(ro, "inside.txt"), "x", 1000)
	putFile(t, filepath.Join(s.remote, "rofile.txt"), "x", 1000)
	noaccess := filepath.Join(s.remote, "noaccess")
	noexec := filepath.Join(s.remote, "noexec")
	putFile(t, filepath.Join(noaccess, "x.txt"), "x", 1000)
	putFile(t, filepath.Join(noexec, "x.txt"), "x", 1000)
	t.Cleanup(func() {
		for _, p := range []string{ro, noaccess, noexec} {
			os.Chmod(p, 0o755)
		}
	})
	os.Chmod(filepath.Join(s.remote, "rofile.txt"), 0o444)
	os.Chmod(ro, 0o555)
	os.Chmod(noaccess, 0)
	os.Chmod(noexec, 0o444)

	r := runIn(t, s, s.proj, "", false, "browse", "--json")
	if r.code != 0 {
		t.Fatalf("root listing: exit %d %s", r.code, r.err)
	}
	var doc struct {
		Entries []struct {
			Name     string `json:"name"`
			Writable bool   `json:"writable"`
		} `json:"entries"`
	}
	json.Unmarshal([]byte(r.out), &doc)
	for _, e := range doc.Entries {
		if e.Name == "rofile.txt" || e.Name == "rofolder" {
			if e.Writable {
				t.Errorf("%s listed as writable", e.Name)
			}
		}
	}
	for _, folder := range []string{"noaccess", "noexec"} {
		for _, args := range [][]string{{"browse", folder, "--json"}, {"browse", folder, "--plain"}} {
			got := runIn(t, s, s.proj, "", false, args...)
			if got.code != 1 || !strings.Contains(got.err, "cannot read "+folder) || strings.Contains(got.err, "not a folder") {
				t.Errorf("%v: exit %d, %s", args, got.code, got.err)
			}
		}
	}
}

func TestBrowseSymlinks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("symbolic links are checked on Linux")
	}
	s := browseSetup(t)
	outside := t.TempDir()
	os.Symlink(filepath.Join(s.remote, "README.md"), filepath.Join(s.remote, "current"))
	os.Symlink(outside, filepath.Join(s.remote, "out"))
	putFile(t, filepath.Join(s.remote, "real", "sub", "x.txt"), "x", 1000)
	os.Symlink(filepath.Join(s.remote, "real"), filepath.Join(s.remote, "alias"))

	r := runIn(t, s, s.proj, "", false, "browse", "--json")
	var doc browseDoc
	json.Unmarshal([]byte(r.out), &doc)
	if typ, _, ok := entryNamed(doc, "current"); !ok || typ != "symlink" {
		t.Errorf("a link is not listed as a symlink: %s", r.out)
	}
	for _, args := range [][]string{{"browse", "current", "--json"}, {"browse", "out", "--json"}, {"browse", "alias/sub", "--json"}} {
		got := runIn(t, s, s.proj, "", false, args...)
		if got.code != 1 {
			t.Errorf("%v: exit %d, want 1 (refused or not a folder): %s", args, got.code, got.err)
		}
	}
}

func TestBrowseIgnoredFolderIsListedAndNotDownloaded(t *testing.T) {
	s := browseSetup(t)
	r := runIn(t, s, s.proj, "", false, "browse", "--json")
	var doc browseDoc
	json.Unmarshal([]byte(r.out), &doc)
	if _, ignored, ok := entryNamed(doc, "node_modules"); !ok || !ignored {
		t.Fatalf("node_modules is not marked ignored: %s", r.out)
	}
	got := runIn(t, s, s.proj, "", false, "down", "node_modules", "-y")
	if got.code != 2 || !strings.Contains(got.err+got.out, "no file matches") {
		t.Errorf("down of an ignored folder: exit %d, %s %s", got.code, got.out, got.err)
	}
}

func TestBrowseTildeRemotePath(t *testing.T) {
	s := newSandbox(t)
	if r := s.run(t, s.proj, "init", "--host", "srv", "--remote-path", "~/sftpx-e2e-xyz"); r.code != 0 {
		t.Fatalf("init: %d %s", r.code, r.err)
	}
	putFile(t, filepath.Join(s.home, "sftpx-e2e-xyz", "app", "x.php"), "x", 1000)
	r := runIn(t, s, s.proj, "", false, "browse", "--json")
	var doc browseDoc
	if r.code != 0 || json.Unmarshal([]byte(r.out), &doc) != nil || len(doc.Entries) != 1 || doc.Entries[0].Name != "app" {
		t.Errorf("tilde root: exit %d, %s %s", r.code, r.out, r.err)
	}
}

func TestBrowseCapTruncatesAndSaysSo(t *testing.T) {
	s := browseSetup(t)
	for i := 0; i < 12; i++ {
		putFile(t, filepath.Join(s.remote, "many", fmt.Sprintf("f%02d.txt", i)), "x", 1000)
	}
	t.Setenv("SFTPX_TEST_BROWSE_MAX", "5")
	r := runIn(t, s, s.proj, "", false, "browse", "many", "--json")
	var doc browseDoc
	if r.code != 0 || json.Unmarshal([]byte(r.out), &doc) != nil || !doc.Truncated || len(doc.Entries) != 5 {
		t.Errorf("cap: exit %d, %s", r.code, r.out)
	}
	plain := runIn(t, s, s.proj, "", false, "browse", "many", "--plain")
	if !strings.Contains(plain.out, "showing the first 5 entries") {
		t.Errorf("plain output does not say it is cut: %s", plain.out)
	}
}

func TestBrowseLookAndQuit(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "q")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.HasPrefix(r.out, "--- frame 1 ---") {
		t.Fatalf("exit %d, out %q", r.code, r.out)
	}
	first := frames(r.out)[0]
	text := strings.Join(first, "\n")
	for _, want := range []string{"sftpx browse  srv:", "download this folder", "aaa/", "README.md", "owner"} {
		if !strings.Contains(text, want) {
			t.Errorf("first frame lacks %q:\n%s", want, text)
		}
	}
	if _, err := os.Stat(filepath.Join(s.proj, "aaa")); err == nil {
		t.Error("quit downloaded something")
	}
}

func TestBrowseNeverAboveTheRoot(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "left q")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.Contains(lastFrame(t, r.out), "at the top: browse never goes above srv:") {
		t.Errorf("left at the root: exit %d, %s", r.code, lastFrame(t, r.out))
	}
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "left left q")
	r = runIn(t, s, s.proj, "", false, "browse", "app")
	if r.code != 0 || !strings.Contains(lastFrame(t, r.out), "at the top") {
		t.Errorf("left twice from app: exit %d, %s", r.code, lastFrame(t, r.out))
	}
}

func TestBrowseCursorMemoryAcrossBack(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter left q")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.Contains(lastFrame(t, r.out), "> app/") {
		t.Errorf("after back the cursor is not on app/: exit %d\n%s", r.code, lastFrame(t, r.out))
	}
}

func TestBrowseDownloadFolderInStreamMode(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter D")
	r := runIn(t, s, s.proj, "y\n", true, "browse")
	if r.code != 0 {
		t.Fatalf("exit %d: %s %s", r.code, r.out, r.err)
	}
	if !strings.Contains(r.out, "browse: download") || !strings.Contains(r.out, "stream mode") {
		t.Errorf("no intro or stream plan: %s", r.out)
	}
	if !strings.Contains(r.err, "/app? [y/N]") {
		t.Errorf("question does not name the folder: %s", r.err)
	}
	if !strings.Contains(r.out, "done:") {
		t.Errorf("no done line: %s", r.out)
	}
	if strings.Join(treeFiles(t, filepath.Join(s.proj, "app")), ",") != strings.Join(treeFiles(t, filepath.Join(s.remote, "app")), ",") {
		t.Error("the local app folder is not the remote one")
	}
	if _, err := os.Stat(filepath.Join(s.proj, "README.md")); err == nil {
		t.Error("a file outside the chosen folder arrived")
	}
}

func TestBrowseAnswerNoOrEmptyChangesNothing(t *testing.T) {
	for _, answer := range []string{"n\n", ""} {
		s := fixtureF(t)
		t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter D")
		r := runIn(t, s, s.proj, answer, true, "browse")
		if r.code != 0 || !strings.Contains(r.err+r.out, "cancelled, nothing was changed") {
			t.Errorf("answer %q: exit %d, %s %s", answer, r.code, r.out, r.err)
		}
		if _, err := os.Stat(filepath.Join(s.proj, "app")); err == nil {
			t.Errorf("answer %q still downloaded", answer)
		}
	}
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter D")
	r := runIn(t, s, s.proj, "yes\n", true, "browse")
	if r.code != 0 {
		t.Fatalf("yes: exit %d %s", r.code, r.err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "app", "app.php")); err != nil {
		t.Errorf("yes did not download: %v", err)
	}
}

func TestBrowseDownloadOneFile(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter down d")
	r := runIn(t, s, s.proj, "y\n", true, "browse")
	if r.code != 0 {
		t.Fatalf("exit %d: %s %s", r.code, r.out, r.err)
	}
	if !strings.Contains(r.err, "get 1 file(s), 5 B from srv:") || !strings.Contains(r.err, "/app/app.php? [y/N]") {
		t.Errorf("question: %s", r.err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "app", "app.php")); err != nil {
		t.Errorf("file did not arrive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "app", "b.txt")); err == nil {
		t.Error("another file arrived")
	}
}

func TestBrowseCompareModeKeepsNewerLocalFile(t *testing.T) {
	s := fixtureF(t)
	putFile(t, filepath.Join(s.proj, "app", "app.php"), "<?php", 1000)
	putFile(t, filepath.Join(s.proj, "app", "b.txt"), "local newer", 2000000000)
	dry := runIn(t, s, s.proj, "", false, "down", "-n", "app")
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter D")
	r := runIn(t, s, s.proj, "y\n", true, "browse")
	if r.code != 0 {
		t.Fatalf("exit %d: %s %s", r.code, r.out, r.err)
	}
	data, err := os.ReadFile(filepath.Join(s.proj, "app", "b.txt"))
	if err != nil || string(data) != "local newer" {
		t.Errorf("the newer local file was overwritten: %q %v", data, err)
	}
	if strings.Contains(dry.out, "routes/r0.php") && !strings.Contains(r.out+r.err, "routes/r0.php") {
		t.Errorf("down -n sends routes/r0.php and browse does not show it:\n%s", r.out)
	}
}

func TestBrowseDownloadWholeRootLikeDown(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "D")
	r := runIn(t, s, s.proj, "y\n", true, "browse")
	if r.code != 0 || !strings.Contains(r.err, "from srv:") || !strings.Contains(r.err, "? [y/N]") {
		t.Fatalf("exit %d: %s %s", r.code, r.out, r.err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "README.md")); err != nil {
		t.Errorf("the whole root did not arrive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "node_modules")); err == nil {
		t.Error("an ignored folder arrived")
	}
}

func TestBrowseOddFolderNameIsDownloadedIntact(t *testing.T) {
	s := fixtureF(t)
	putFile(t, filepath.Join(s.remote, "a b'c", "inner.txt"), "in", 1000)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "d")
	r := runIn(t, s, s.proj, "y\n", true, "browse")
	if r.code != 0 {
		t.Fatalf("exit %d: %s %s", r.code, r.out, r.err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "a b'c", "inner.txt")); err != nil {
		t.Errorf("the folder did not arrive intact: %v", err)
	}
}

func TestBrowseFilterAndEscClear(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "text:app esc q")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.Contains(r.out, `1 of 4 match "app"`) {
		t.Errorf("filter count: exit %d\n%s", r.code, r.out)
	}
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "text:app enter q")
	r = runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.Contains(lastFrame(t, r.out), "download this folder: app") {
		t.Errorf("enter on a match: exit %d\n%s", r.code, lastFrame(t, r.out))
	}
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "text:app esc q")
	r = runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.Contains(lastFrame(t, r.out), "aaa/") {
		t.Errorf("esc did not clear the filter: exit %d\n%s", r.code, lastFrame(t, r.out))
	}
}

func TestBrowseIgnoredEntryRefusedWithText(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down down d q")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.Contains(r.out, "is ignored by") {
		t.Errorf("ignored entry: exit %d\n%s", r.code, r.out)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "node_modules")); err == nil {
		t.Error("an ignored folder was downloaded")
	}
}

func TestBrowseReloadKeepsTheCursorOnTheSameName(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter left r q")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.Contains(lastFrame(t, r.out), "> app/") {
		t.Errorf("reload: exit %d\n%s", r.code, lastFrame(t, r.out))
	}
}

func TestBrowseFirstListingFailureNamesTheError(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	if err := os.RemoveAll(s.remote); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "q")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 1 || !strings.Contains(r.err, "remote folder does not exist") {
		t.Errorf("exit %d, stderr %s", r.code, r.err)
	}
}

func TestBrowseInputEndingWithoutChoiceIsAnError(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 1 || !strings.Contains(r.err, "the terminal input was closed") {
		t.Errorf("exit %d, %s", r.code, r.err)
	}
}

func TestBrowseSizeHookGivesThatManyLines(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "q")
	t.Setenv("SFTPX_TEST_BROWSE_SIZE", "40x12")
	r := runIn(t, s, s.proj, "", false, "browse")
	first := frames(r.out)[0]
	if len(first) != 12 {
		t.Fatalf("%d lines, want 12:\n%s", len(first), strings.Join(first, "\n"))
	}
	for _, l := range first {
		if len([]rune(l)) > 39 {
			t.Errorf("line wider than 39 columns: %q", l)
		}
	}
	if strings.Contains(strings.Join(first, "\n"), "OWNER") {
		t.Error("the owner column is shown at 40 columns")
	}
}

func TestBrowseFailedDownloadExitsOneWithStderr(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root Unix user to make an unreadable remote file")
	}
	s := fixtureF(t)
	locked := filepath.Join(s.remote, "app", "locked.txt")
	putFile(t, locked, "secret", 1000)
	os.Chmod(locked, 0)
	t.Cleanup(func() { os.Chmod(locked, 0o644) })
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter D")
	r := runIn(t, s, s.proj, "y\n", true, "browse")
	if r.code != 1 || r.err == "" {
		t.Errorf("exit %d, stderr %q", r.code, r.err)
	}
}

func TestBrowseDownloadWithoutTerminalNeedsConfirmation(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "down enter D")
	r := runIn(t, s, s.proj, "y\n", false, "browse")
	if r.code != 2 || !strings.Contains(r.err, "needs confirmation: add -y") {
		t.Errorf("exit %d, %s %s", r.code, r.out, r.err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "app")); err == nil {
		t.Error("a piped answer downloaded the folder")
	}
}

func TestBrowseHintsNameAPathThatDownTakesFromTheCurrentFolder(t *testing.T) {
	s := fixtureF(t)
	inner := filepath.Join(s.proj, "app")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	plain := runIn(t, s, inner, "", false, "browse", "routes", "--plain")
	if plain.code != 0 || !strings.Contains(plain.out, "download: sftpx down routes -y ") {
		t.Fatalf("exit %d: the hint must name the path from this folder:\n%s %s", plain.code, plain.out, plain.err)
	}
	dry := runIn(t, s, inner, "", false, "down", "routes", "-n")
	if dry.code != 0 {
		t.Errorf("the hinted path is not taken by down: exit %d, %s %s", dry.code, dry.out, dry.err)
	}
	file := runIn(t, s, inner, "", false, "browse", "app.php", "--json")
	if file.code != 1 || !strings.Contains(file.err, "To get a file: sftpx down app.php") {
		t.Errorf("is-file hint from a subfolder: exit %d, %s", file.code, file.err)
	}
	rootHint := runIn(t, s, s.proj, "", false, "browse", "app", "--plain")
	if !strings.Contains(rootHint.out, "download: sftpx down app -y ") {
		t.Errorf("hint from the project root:\n%s", rootHint.out)
	}
}
