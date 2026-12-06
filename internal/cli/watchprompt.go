package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"sftpx/internal/watch"
)

const (
	promptMaxPaths = 10
	promptMaxLen   = 80
)

// deletePromptText is the text of the delete window (SPEC 10.7): at most 12 lines.
func deletePromptText(project, remote string, paths []string) string {
	n := len(paths)
	var b strings.Builder
	fmt.Fprintf(&b, "sftpx: %s\n", cleanText(project))
	fmt.Fprintf(&b, "Delete %s on %s ?", nFilesText(n), cleanText(remote))
	for i, p := range paths {
		if i == promptMaxPaths {
			break
		}
		b.WriteString("\n  " + shortenPath(cleanText(p), promptMaxLen))
	}
	if n > promptMaxPaths {
		fmt.Fprintf(&b, "\n  ... and %d more", n-promptMaxPaths)
	}
	return b.String()
}

func nFilesText(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// shortenPath cuts the middle of a long path, keeping its start and its end.
func shortenPath(p string, width int) string {
	runes := []rune(p)
	if len(runes) <= width {
		return p
	}
	keep := (width - 1) / 2
	return string(runes[:keep]) + "…" + string(runes[len(runes)-keep:])
}

// noDesktopAsker is the answer when no window can be shown: nothing is deleted.
type noDesktopAsker struct{}

func (noDesktopAsker) ConfirmDeletes(context.Context, string, string, []string) (watch.Answer, error) {
	return watch.No, watch.ErrNoDesktop
}

type fixedAsker struct{ answer watch.Answer }

func (f fixedAsker) ConfirmDeletes(context.Context, string, string, []string) (watch.Answer, error) {
	return f.answer, nil
}

// waitAsker never answers: the question stays open until the watch ends (test hook value "wait").
type waitAsker struct{}

func (waitAsker) ConfirmDeletes(ctx context.Context, _, _ string, _ []string) (watch.Answer, error) {
	<-ctx.Done()
	return watch.No, ctx.Err()
}

// chooseAsker reads the test hook SFTPX_TEST_DELETE_ANSWER (yes, no, nodesktop, wait) or picks the real window.
func chooseAsker() watch.Asker {
	switch os.Getenv("SFTPX_TEST_DELETE_ANSWER") {
	case "yes":
		return fixedAsker{watch.Yes}
	case "no":
		return fixedAsker{watch.No}
	case "nodesktop":
		return noDesktopAsker{}
	case "wait":
		return waitAsker{}
	}
	return platformAsker()
}
