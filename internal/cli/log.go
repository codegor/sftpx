package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"sftpx/internal/config"
	"sftpx/internal/proj"
)

const (
	logPollEvery = 250 * time.Millisecond
	logNoLogLine = "no log yet: .sftpx/log (the watch has not run here; start it with: sftpx start)"
	logStopLine  = "-- the watch stopped (the log continues if it starts again) --"
)

func (e *env) cmdLog(args []string) (int, error) {
	fs := newFlags("log")
	n := fs.Int("n", 20, "")
	all := fs.Bool("all", false, "")
	follow := fs.Bool("f", false, "")
	noFollow := fs.Bool("no-follow", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("log", fs, args, err)
	}
	if len(pos) > 1 {
		return 2, errors.New("log takes one project name at most (see: sftpx log --help)")
	}
	if *follow && *noFollow {
		return 2, errors.New("use one of -f and --no-follow")
	}
	if *n < 0 {
		return 2, errors.New("-n needs a number of lines, 0 or more (see: sftpx log --help)")
	}
	root, err := e.logRoot(pos)
	if err != nil {
		return 2, err
	}
	doFollow := *follow || (!*noFollow && isTerminal(e.stdout))
	return e.showLog(root, *n, *all, doFollow)
}

// logRoot is the project of the name, or else the project of the current folder (walking up, like status).
func (e *env) logRoot(pos []string) (string, error) {
	if len(pos) == 1 {
		t, err := proj.Resolve(pos[0])
		if err != nil {
			return "", err
		}
		return t.Root, nil
	}
	_, root, _, err := config.Load(workDir())
	return root, err
}

func (e *env) showLog(root string, n int, all, follow bool) (int, error) {
	path := proj.LogPath(root)
	data, offset, err := proj.ReadFrom(path, 0)
	missing := err != nil && errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return 1, err
	}
	if missing {
		fmt.Fprintln(e.stderr, logNoLogLine)
		if !follow {
			return 0, nil
		}
	}
	lines, rest := proj.SplitComplete(data)
	if !all && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for _, l := range lines {
		e.printLogLineErr(l)
	}
	if !follow {
		return 0, nil
	}
	return e.followLog(root, offset, rest), nil
}

// followLog prints new lines until Ctrl+C (exit 0). A closed pipe ends it too. The watch's start and stop show as a
// note line, once per stop.
func (e *env) followLog(root string, offset int64, partial []byte) int {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	defer signal.Stop(sigs)
	path := proj.LogPath(root)
	stoppedShown := false
	for {
		select {
		case <-sigs:
			return 0
		case <-time.After(logPollEvery):
		}
		running := proj.LockedBy(root) != 0
		if !running && !stoppedShown {
			fmt.Fprintln(e.stderr, logStopLine)
			stoppedShown = true
		} else if running {
			stoppedShown = false
		}
		lines, rest, next, err := followChunk(path, offset, partial)
		if err != nil {
			continue
		}
		offset, partial = next, rest
		for _, l := range lines {
			if err := e.printLogLineErr(l); err != nil {
				return 0
			}
		}
	}
}

// followChunk returns the complete lines the log gained since offset. When the file is shorter than offset it was
// rotated: the partial line of the old file is dropped, it must not start the new file's first line.
func followChunk(path string, offset int64, partial []byte) (lines []string, rest []byte, next int64, err error) {
	if fi, statErr := os.Stat(path); statErr == nil && fi.Size() < offset {
		partial = nil
	}
	data, next, err := proj.ReadFrom(path, offset)
	if err != nil {
		return nil, partial, offset, err
	}
	lines, rest = proj.SplitComplete(append(partial, data...))
	return lines, rest, next, nil
}

func (e *env) printLogLineErr(line string) error {
	if colorOn(e.stdout) && strings.Contains(line, "  ! ") {
		line = "\x1b[31m" + line + "\x1b[0m"
	}
	_, err := fmt.Fprintln(e.stdout, line)
	return err
}
