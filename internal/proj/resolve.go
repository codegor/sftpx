package proj

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sftpx/internal/config"
	"sftpx/internal/registry"
	"sftpx/internal/state"
)

// Target is one project that a command acts on. Cfg is nil when its config cannot be loaded (stop still works).
type Target struct {
	Root  string
	Cfg   *config.Config
	Entry registry.Project
}

// Resolve finds the project of a command. Without a name: the current folder only (it must hold a config or a lock).
// With a name: the registry, exact name first, then a unique case-insensitive match.
func Resolve(name string) (Target, error) {
	if name == "" {
		return resolveHere()
	}
	matches, err := registry.Find(name)
	if err != nil {
		return Target{}, err
	}
	switch {
	case len(matches) == 0:
		return Target{}, unknownName(name)
	case len(matches) > 1:
		paths := make([]string, 0, len(matches))
		for _, m := range matches {
			paths = append(paths, m.Path)
		}
		return Target{}, fmt.Errorf("name %q is used by %d projects (%s); set \"name\" in one of the configs, or run the command in the folder",
			name, len(matches), strings.Join(paths, ", "))
	}
	entry := matches[0]
	if _, err := os.Stat(entry.Path); err != nil {
		return Target{}, fmt.Errorf("project %q is missing: %s does not exist (remove it in: sftpx ui)", name, entry.Path)
	}
	return target(entry.Path, entry)
}

func resolveHere() (Target, error) {
	wd, err := os.Getwd()
	if err != nil {
		return Target{}, err
	}
	for _, rel := range []string{filepath.Join(".sftpx", "config.json"), filepath.Join(".vscode", "sftp.json"), filepath.Join(".sftpx", "lock")} {
		if _, err := os.Stat(filepath.Join(wd, rel)); err == nil {
			return target(wd, registry.Project{Path: wd})
		}
	}
	return Target{}, errors.New("no config in this folder; run it in the project folder or give a name from \"sftpx ps\"")
}

func target(root string, entry registry.Project) (Target, error) {
	t := Target{Root: root, Entry: entry}
	cfg, cfgRoot, _, err := config.Load(root)
	if err == nil && samePath(cfgRoot, root) {
		t.Cfg = cfg
	}
	if entry.Name == "" {
		t.Entry.Name = filepath.Base(root)
		if t.Cfg != nil && t.Cfg.Name != "" {
			t.Entry.Name = t.Cfg.Name
		}
	}
	return t, nil
}

func unknownName(name string) error {
	list, err := registry.List()
	if err != nil || len(list) == 0 {
		return fmt.Errorf("unknown project %q; none yet (see: sftpx ps)", name)
	}
	names := make([]string, 0, len(list))
	for _, p := range list {
		names = append(names, p.Name)
	}
	return fmt.Errorf("unknown project %q; known: %s (see: sftpx ps)", name, strings.Join(names, ", "))
}

// LockedBy returns the pid of a live watch in root, or 0.
func LockedBy(root string) int {
	pid, ok := state.ReadLock(root)
	if !ok || !state.PidAlive(pid) {
		return 0
	}
	return pid
}
