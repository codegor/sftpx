package cli

import (
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mattn/go-isatty"

	"sftpx/internal/compare"
)

func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	if !ok {
		return false
	}
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

func colorOn(w io.Writer) bool {
	return isTerminal(w) && os.Getenv("NO_COLOR") == ""
}

func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(1024*1024*1024))
	}
}

func mtimeText(sec float64) string {
	return time.Unix(int64(sec), 0).Local().Format("2006-01-02 15:04")
}

func modified(r compare.Row) string {
	newest := math.Inf(-1)
	if r.Local != nil {
		newest = math.Max(newest, r.Local.Mtime)
	}
	if r.Remote != nil {
		newest = math.Max(newest, r.Remote.Mtime)
	}
	return mtimeText(newest)
}

func renderRows(w io.Writer, rows []compare.Row) {
	table := make([][]string, 0, len(rows))
	for _, r := range rows {
		local, remote := "-", "-"
		if r.Local != nil {
			local = humanSize(r.Local.Size)
		}
		if r.Remote != nil {
			remote = humanSize(r.Remote.Size)
		}
		path := r.Path
		if r.Remote != nil && !r.Remote.Writable {
			path += " !ro"
		}
		table = append(table, []string{r.Status, local, remote, modified(r), path})
	}
	renderTable(w, []string{"STATUS", "LOCAL", "REMOTE", "MODIFIED", "PATH"}, table, colorOn(w))
}

// renderTable lays out columns with two spaces between them. With color set, the status
// column is coloured after its width is known, so the escape codes do not shift the columns.
func renderTable(w io.Writer, heads []string, rows [][]string, color bool) {
	if !color {
		renderColumns(w, heads, rows, -1, nil)
		return
	}
	renderColumns(w, heads, rows, 0, func(i int) string { return statusCode(rows[i][0]) })
}

// renderColumns lays out columns with two spaces between them. codeOf gives the colour of cell codeCol
// in row i; it is applied after the widths are known, so the escape codes do not shift the columns.
func renderColumns(w io.Writer, heads []string, rows [][]string, codeCol int, codeOf func(i int) string) {
	widths := make([]int, len(heads))
	for i, h := range heads {
		widths[i] = utf8.RuneCountInString(h)
	}
	for _, r := range rows {
		for i, c := range r {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	line := func(cells []string, code string) {
		var b strings.Builder
		last := len(cells) - 1
		for i, c := range cells {
			text := c
			if code != "" && i == codeCol {
				text = "\x1b[" + code + "m" + c + "\x1b[0m"
			}
			b.WriteString(text)
			if i < last {
				b.WriteString(strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c)+2))
			}
		}
		b.WriteString("\n")
		io.WriteString(w, b.String())
	}
	line(heads, "")
	for i, r := range rows {
		code := ""
		if codeOf != nil {
			code = codeOf(i)
		}
		line(r, code)
	}
}

func statusCode(status string) string {
	switch status {
	case compare.Same:
		return "32"
	case compare.Skipped:
		return "2"
	}
	return "33"
}

func statusCounts(rows []compare.Row) map[string]int {
	m := map[string]int{"total": len(rows)}
	for _, s := range compare.Statuses {
		m[s] = 0
	}
	for _, r := range rows {
		m[r.Status]++
	}
	return m
}

func summaryLine(rows []compare.Row) string {
	if len(rows) == 0 {
		return "0 files"
	}
	counts := statusCounts(rows)
	var parts []string
	for _, s := range compare.Statuses {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[s], s))
		}
	}
	return fmt.Sprintf("%s: %s", plural(len(rows)), strings.Join(parts, ", "))
}

func plural(n int) string {
	return countOf(n, "file", "files")
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
