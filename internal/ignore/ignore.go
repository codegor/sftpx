package ignore

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

type rule struct {
	re      *regexp.Regexp
	dirOnly bool
}

type Matcher struct {
	rules []rule
}

func New(patterns []string) *Matcher {
	m := &Matcher{}
	m.add("/.sftpx/")
	m.add("/.git/")
	m.add(".*.sftpx-part")
	for _, p := range patterns {
		m.add(p)
	}
	return m
}

func (m *Matcher) add(pattern string) {
	dirOnly := strings.HasSuffix(pattern, "/")
	pattern = strings.TrimSuffix(pattern, "/")
	anchored := strings.Contains(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	if pattern == "" {
		return
	}
	expr := "(?s)^" + globExpr(pattern) + "$"
	if !anchored {
		expr = "(?s)^(?:.*/)?" + globExpr(pattern) + "$"
	}
	m.rules = append(m.rules, rule{re: regexp.MustCompile(expr), dirOnly: dirOnly})
}

func (m *Matcher) Match(rel string, isDir bool) bool {
	parts := strings.Split(rel, "/")
	for i := 1; i <= len(parts); i++ {
		p := strings.Join(parts[:i], "/")
		dir := i < len(parts) || isDir
		for _, r := range m.rules {
			if r.dirOnly && !dir {
				continue
			}
			if r.re.MatchString(p) {
				return true
			}
		}
	}
	return false
}

func globExpr(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); {
		switch {
		case strings.HasPrefix(p[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 3
		case strings.HasPrefix(p[i:], "**"):
			b.WriteString(".*")
			i += 2
		case p[i] == '*':
			b.WriteString("[^/]*")
			i++
		case p[i] == '?':
			b.WriteString("[^/]")
			i++
		default:
			r, size := utf8.DecodeRuneInString(p[i:])
			b.WriteString(regexp.QuoteMeta(string(r)))
			i += size
		}
	}
	return b.String()
}
