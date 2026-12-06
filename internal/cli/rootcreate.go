package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"sftpx/internal/browse"
	"sftpx/internal/transport"
)

const missingRootRetry = "; or run again with -y to create it empty"

func rootMissingErr(name string) error {
	return fmt.Errorf("remote folder does not exist: %s%s%s", name, missingRootHint, missingRootRetry)
}

func isMissingRoot(err error) bool {
	var de *browse.DirErr
	return errors.As(err, &de) && de.Kind == "missing-root"
}

func remoteRootMissing(ctx context.Context, rem transport.Remote) (bool, error) {
	var out bytes.Buffer
	if err := rem.Run(ctx, transport.RootProbeScript(rem.Path()), nil, &out, nil); err != nil {
		return false, err
	}
	return out.String() == "MISSING", nil
}

// makeMissingRoot asks (with a terminal, unless -y) and creates the remote folder. It returns nil once the folder
// exists; "created" goes to stderr in JSON mode so stdout stays one document.
func (e *env) makeMissingRoot(ctx context.Context, rem transport.Remote, cfgFile string, in *bufio.Reader, yes, tty, asJSON bool) error {
	name := rem.Describe()
	switch {
	case yes:
	case tty:
		fmt.Fprintf(e.stderr, "Remote folder %s does not exist. Create it? [y/N] ", name)
		if !readYes(in) {
			return fmt.Errorf("remote folder does not exist: %s; nothing was created", name)
		}
	default:
		return rootMissingErr(name)
	}
	if err := rem.Run(ctx, transport.MkRootScript(rem.Path()), nil, io.Discard, nil); err != nil {
		return fmt.Errorf(`cannot create the remote folder %s: %v (check "remotePath" in %s, or ask the owner of the parent folder to create it)`, name, err, cfgFile)
	}
	out := e.stdout
	if asJSON {
		out = e.stderr
	}
	fmt.Fprintf(out, "created %s\n", name)
	return nil
}
