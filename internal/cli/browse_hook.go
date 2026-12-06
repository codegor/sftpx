package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"sftpx/internal/term"
)

// browseTest is the scripted picker of the end-to-end tests: SFTPX_TEST_BROWSE_KEYS holds the key tokens,
// SFTPX_TEST_BROWSE_SIZE the size. The terminal check and the raw terminal are skipped.
type browseTest struct {
	tokens     []string
	cols, rows int
}

func browseHook() *browseTest {
	spec, ok := os.LookupEnv("SFTPX_TEST_BROWSE_KEYS")
	if !ok {
		return nil
	}
	t := &browseTest{tokens: strings.Fields(spec), cols: 80, rows: 24}
	if size := os.Getenv("SFTPX_TEST_BROWSE_SIZE"); size != "" {
		fmt.Sscanf(size, "%dx%d", &t.cols, &t.rows)
	}
	return t
}

var namedKeys = map[string]term.Key{
	"up":    {Kind: term.KeyUp},
	"down":  {Kind: term.KeyDown},
	"left":  {Kind: term.KeyLeft},
	"right": {Kind: term.KeyRight},
	"pgup":  {Kind: term.KeyPgUp},
	"pgdn":  {Kind: term.KeyPgDn},
	"home":  {Kind: term.KeyHome},
	"end":   {Kind: term.KeyEnd},
	"enter": {Kind: term.KeyEnter},
	"esc":   {Kind: term.KeyEsc},
	"bs":    {Kind: term.KeyBackspace},
	"del":   {Kind: term.KeyDelete},
	"tab":   {Kind: term.KeyTab},
	"ctrlc": {Kind: term.KeyCtrlC},
	"ctrld": {Kind: term.KeyCtrlD},
	"ctrlu": {Kind: term.KeyCtrlU},
	"space": {Kind: term.KeyRune, Rune: ' '},
}

// keys turns the tokens into keys: a name, text:<chars>, or the characters of a token.
func (t *browseTest) keys() []term.Key {
	var out []term.Key
	for _, tok := range t.tokens {
		if k, ok := namedKeys[tok]; ok {
			out = append(out, k)
			continue
		}
		text, _ := strings.CutPrefix(tok, "text:")
		for _, r := range text {
			out = append(out, term.Key{Kind: term.KeyRune, Rune: r})
		}
	}
	return out
}

// scriptedKeys gives the keys in order and then the end of the input.
type scriptedKeys struct {
	keys []term.Key
}

func (s *scriptedKeys) Next(wait time.Duration) (term.Key, error) {
	if len(s.keys) == 0 {
		return term.Key{}, io.EOF
	}
	k := s.keys[0]
	s.keys = s.keys[1:]
	return k, nil
}
