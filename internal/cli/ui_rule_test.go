package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestUiRefusesWithoutTerminalAndWithoutNoOpen(t *testing.T) {
	t.Setenv("SFTPX_TEST_TTY", "")
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
	code, err := e.cmdUi(nil)
	if code != 2 || err == nil || !strings.Contains(err.Error(), "ui needs a terminal") || !strings.Contains(err.Error(), "--no-open") {
		t.Fatalf("code %d, err %v", code, err)
	}
	if out.Len() != 0 || errb.Len() != 0 {
		t.Fatalf("ui printed before refusing: stdout %q stderr %q", out.String(), errb.String())
	}
}
