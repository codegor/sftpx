package ignore

import "testing"

func TestMatch(t *testing.T) {
	cases := []struct {
		name     string
		patterns []string
		path     string
		isDir    bool
		want     bool
	}{
		{"glob matches any depth", []string{"*.log"}, "a/b/x.log", false, true},
		{"glob skips other names", []string{"*.log"}, "a/b/x.txt", false, false},
		{"folder pattern matches the folder", []string{"node_modules/"}, "a/node_modules", true, true},
		{"folder pattern skips a file of that name", []string{"node_modules/"}, "node_modules", false, false},
		{"folder pattern drops its contents", []string{"node_modules/"}, "a/node_modules/x/y.js", false, true},
		{"leading slash anchors to root", []string{"/build"}, "build", true, true},
		{"anchored pattern not at other depth", []string{"/build"}, "a/build", true, false},
		{"slash pattern matches from root", []string{"docs/*.md"}, "docs/a.md", false, true},
		{"star does not cross a slash", []string{"docs/*.md"}, "docs/x/a.md", false, false},
		{"double star inside a folder", []string{"build/**"}, "build/a/b.c", false, true},
		{"double star at any depth", []string{"**/tmp"}, "x/y/tmp", true, true},
		{"question mark is one character", []string{"?.txt"}, "a.txt", false, true},
		{"question mark is not two", []string{"?.txt"}, "ab.txt", false, false},
		{"sftpx folder always ignored", nil, ".sftpx", true, true},
		{"sftpx folder only at root", nil, "a/.sftpx", true, false},
		{"git folder always ignored", nil, ".git/config", false, true},
		{"glob matches below a folder name with a newline", []string{"*.log"}, "a\nb/x.log", false, true},
		{"double star crosses a newline", []string{"build/**"}, "build/a\nb/c", false, true},
		{"folder pattern below a folder name with a newline", []string{"node_modules/"}, "a\nb/node_modules", true, true},
		{"anchored pattern with a newline in the name", []string{"docs/*.md"}, "docs/a\nb.md", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := New(c.patterns).Match(c.path, c.isDir)
			if got != c.want {
				t.Errorf("Match(%q, dir=%v) = %v, want %v", c.path, c.isDir, got, c.want)
			}
		})
	}
}
