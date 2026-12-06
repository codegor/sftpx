package tray

import "strings"

const sessionHint = `run "sftpx tray" in a Terminal window on the Mac itself`

// CheckSession refuses a start where no desktop is reachable (part 7, 6.2): an ssh session, or a launchd session that
// has no window server. A doubt lets the tray try; AppKit then reports the failure in tray.err.
func CheckSession(getenv func(string) string, managerName func() (string, error)) error {
	for _, key := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if getenv(key) != "" {
			return &sessionError{"no desktop session here (this is an ssh session): " + sessionHint}
		}
	}
	name, err := managerName()
	if err != nil {
		return nil
	}
	switch strings.TrimSpace(name) {
	case "LoginWindow", "Background", "System":
		return &sessionError{`no desktop session here (launchd session "` + strings.TrimSpace(name) + `"): ` + sessionHint}
	}
	return nil
}

type sessionError struct{ msg string }

func (e *sessionError) Error() string { return e.msg }
