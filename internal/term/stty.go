package term

import (
	"strconv"
	"strings"
)

// parseSttySize reads the "<rows> <cols>" text of stty size.
func parseSttySize(text string) (rows, cols int, ok bool) {
	f := strings.Fields(text)
	if len(f) != 2 {
		return 0, 0, false
	}
	r, err1 := strconv.Atoi(f[0])
	c, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || r <= 0 || c <= 0 {
		return 0, 0, false
	}
	return r, c, true
}

// parseSttyFlags reports whether a "stty -a" listing is in single-key mode: icanon and echo are both off.
func parseSttyFlags(text string) bool {
	on := map[string]bool{}
	for _, f := range strings.Fields(text) {
		on[f] = true
	}
	return on["-icanon"] && on["-echo"]
}
