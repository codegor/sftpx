package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"sftpx/internal/transport"
	"sftpx/internal/traymodel"
)

// trayAgentInstall writes the LaunchAgent of macOS (part 7, 7). state is "installed", "unchanged" or "changed"; bak is the
// file that kept a different old one.
func trayAgentInstall(home, exe string) (state, bak string, err error) {
	path := traymodel.AgentPath(home)
	want := traymodel.AgentPlist(exe)
	old, readErr := os.ReadFile(path)
	switch {
	case readErr == nil && bytes.Equal(old, want):
		return "unchanged", "", nil
	case readErr == nil:
		bak = path + ".bak"
		if err := os.Rename(path, bak); err != nil {
			return "", "", err
		}
		state = "changed"
	case errors.Is(readErr, fs.ErrNotExist):
		state = "installed"
	default:
		return "", "", readErr
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	tmp, err := os.CreateTemp(dir, ".sftpx-agent-*")
	if err != nil {
		return "", "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(want); err != nil {
		tmp.Close()
		return "", "", err
	}
	if err := tmp.Close(); err != nil {
		return "", "", err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return "", "", err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", "", err
	}
	return state, bak, nil
}

// trayAgentUninstall removes the LaunchAgent only when it holds our label; state is "removed" or "absent".
func trayAgentUninstall(home string) (state string, err error) {
	path := traymodel.AgentPath(home)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "absent", nil
	}
	if err != nil {
		return "", err
	}
	if !bytes.Contains(b, []byte("<string>"+traymodel.AgentLabel+"</string>")) {
		return "", fmt.Errorf("%s does not look like an sftpx agent file; not removed", path)
	}
	if err := os.Remove(path); err != nil {
		return "", fmt.Errorf("could not remove %s: %v", path, err)
	}
	return "removed", nil
}

// trayAgent is `sftpx tray --install | --uninstall` on macOS: it writes or removes one file and runs no other program.
func (e *env) trayAgent(install bool) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 1, err
	}
	if !install {
		return e.trayAgentRemove(home)
	}
	exe, err := trayExe()
	if err != nil {
		return 1, err
	}
	path := traymodel.AgentPath(home)
	state, bak, err := trayAgentInstall(home, exe)
	if err != nil {
		return 1, fmt.Errorf("could not write %s: %v", path, err)
	}
	runs := "  runs: " + traymodel.RunValue(exe) + "   (at every login)"
	switch state {
	case "unchanged":
		fmt.Fprintf(e.stdout, "already installed, not changed: %s\n", path)
		fmt.Fprintln(e.stdout, runs)
	case "changed":
		fmt.Fprintf(e.stdout, "changed: %s\n", path)
		fmt.Fprintln(e.stdout, runs)
		fmt.Fprintf(e.stdout, "the old file is saved as %s\n", bak)
	default:
		fmt.Fprintf(e.stdout, "installed: %s\n", path)
		fmt.Fprintln(e.stdout, runs)
		fmt.Fprintln(e.stdout, "  the file points at that sftpx; if you move or rename it, run: sftpx tray --install")
		fmt.Fprintf(e.stdout, "macOS loads it at your next login. To load it now: launchctl bootstrap gui/%d %s\n",
			os.Getuid(), transport.ShellQuote(path))
		fmt.Fprintln(e.stdout, `at its start the tray starts again the watches that ended without stopping (a restart); to switch that off, add --no-restart after "tray" in that file`)
		fmt.Fprintln(e.stdout, "remove it with: sftpx tray --uninstall")
	}
	return 0, nil
}

func (e *env) trayAgentRemove(home string) (int, error) {
	state, err := trayAgentUninstall(home)
	if err != nil {
		return 1, err
	}
	if state == "absent" {
		fmt.Fprintln(e.stdout, "not installed, nothing to remove")
		return 0, nil
	}
	fmt.Fprintf(e.stdout, "removed: %s\n", traymodel.AgentPath(home))
	fmt.Fprintln(e.stdout, "a running tray stays until you choose Exit in its menu")
	fmt.Fprintf(e.stdout, "if launchd has it loaded, unload it with: launchctl bootout gui/%d/%s\n", os.Getuid(), traymodel.AgentLabel)
	return 0, nil
}

func trayStartedText(pid int) string {
	if trayGOOS == "darwin" {
		return fmt.Sprintf("tray started (pid %d). Look for the SFTP icon in the menu bar at the top right; macOS may hide it when the menu bar is full.", pid)
	}
	return fmt.Sprintf("tray started (pid %d). Look for the SFTP icon near the clock; Windows may keep it under the ^ arrow.", pid)
}

func trayForegroundText(pid int) string {
	if trayGOOS == "darwin" {
		return fmt.Sprintf("tray running (pid %d); Exit it from its menu or press Ctrl+C", pid)
	}
	return fmt.Sprintf("tray running (pid %d); Exit it from its menu", pid)
}
