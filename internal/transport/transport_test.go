package transport

import (
	"os/exec"
	"strings"
	"testing"
)

func TestShellQuoteRoundTrip(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	cases := []string{"plain", "with space", "it's", `back\slash`, "$HOME `x`", "two\nlines", `naïve "q"`, "tab\there"}
	for _, s := range cases {
		out, err := exec.Command(bash, "-c", "printf '%s' "+ShellQuote(s)).Output()
		if err != nil {
			t.Fatalf("bash failed for %q: %v", s, err)
		}
		if string(out) != s {
			t.Errorf("%q came back as %q", s, out)
		}
	}
}

func TestListScriptQuotesPath(t *testing.T) {
	script := ListScript("/var/www/it's here")
	if !strings.HasPrefix(script, "set -uo pipefail\n") {
		t.Errorf("script does not start with set -uo pipefail")
	}
	if !strings.Contains(script, "cd -- "+ShellQuote("/var/www/it's here")) {
		t.Errorf("remote path is not quoted in:\n%s", script)
	}
}
