package transport

import (
	"bytes"
	"strings"
)

const recordTag = "@sftpx\t"

type Record struct {
	Kind   string
	Fields []string
}

// fieldCount is how many fields each kind carries, the path (when there is one) last. The path may
// hold tabs, so the split stops at this count.
var fieldCount = map[string]int{
	"ROOT": 1, "PERM": 3, "PERMREAD": 2, "GONE": 1, "TYPE": 1, "FAIL": 2, "OK": 3,
	"DEL": 1, "DELFAIL": 3, "RMDIR": 1, "TARERR": 1, "NOTE": 3, "END": 1,
	"HELLO": 2, "DONE": 2, "OUT": 2, "OUTBIG": 1, "PROG": 2, "ST": 4, "ABSENT": 1,
}

// RecordWriter splits a stderr stream of the remote scripts into control records and plain text.
type RecordWriter struct {
	OnRecord func(Record)
	OnText   func(string)
	pending  []byte
}

func (w *RecordWriter) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		i := bytes.IndexByte(w.pending, 0)
		if i < 0 {
			break
		}
		seg := string(w.pending[:i])
		w.pending = w.pending[i+1:]
		w.segment(seg)
	}
	return len(p), nil
}

// Flush hands over a last segment that has no closing NUL, as plain text.
func (w *RecordWriter) Flush() {
	if len(w.pending) > 0 {
		w.segment(string(w.pending))
	}
	w.pending = nil
}

func (w *RecordWriter) segment(seg string) {
	if seg == "" {
		return
	}
	if body, ok := strings.CutPrefix(seg, recordTag); ok {
		kind, rest, _ := strings.Cut(body, "\t")
		n, known := fieldCount[kind]
		if !known {
			n = -1
		}
		var fields []string
		if rest != "" || known {
			if n > 0 {
				fields = strings.SplitN(rest, "\t", n)
			} else {
				fields = strings.Split(rest, "\t")
			}
		}
		if w.OnRecord != nil {
			w.OnRecord(Record{Kind: kind, Fields: fields})
		}
		return
	}
	if w.OnText != nil {
		w.OnText(seg)
	}
}

// plainText is what remains of a stderr capture once control records are removed.
func plainText(s string) string {
	var keep []string
	for _, seg := range strings.Split(s, "\x00") {
		if seg == "" || strings.HasPrefix(seg, recordTag) {
			continue
		}
		keep = append(keep, seg)
	}
	return strings.Join(keep, "\n")
}

// EncodeRecord returns the bytes a script emits for r; Conn hands records on in this form.
func EncodeRecord(r Record) []byte {
	return []byte("\x00@sftpx\t" + strings.Join(append([]string{r.Kind}, r.Fields...), "\t") + "\x00")
}
