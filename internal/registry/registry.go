package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Project struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".sftpx", "projects"), nil
}

func List() ([]Project, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Project
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%s: %v", p, err)
	}
	return list, nil
}

// Add lists the folder under name. A folder that is listed under another name gets the new name.
func Add(name, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	list, err := List()
	if err != nil {
		return err
	}
	for i, pr := range list {
		if samePath(pr.Path, abs) {
			if pr.Name == name {
				return nil
			}
			list[i].Name = name
			return save(list)
		}
	}
	return save(append(list, Project{Name: name, Path: abs}))
}

// Remove drops the entry of a folder; a folder that is not listed is not an error.
func Remove(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	list, err := List()
	if err != nil {
		return err
	}
	kept := list[:0:0]
	for _, pr := range list {
		if !samePath(pr.Path, abs) {
			kept = append(kept, pr)
		}
	}
	if len(kept) == len(list) {
		return nil
	}
	return save(kept)
}

// Find returns the entries called name: the exact matches, or else the case-insensitive ones.
func Find(name string) ([]Project, error) {
	list, err := List()
	if err != nil {
		return nil, err
	}
	var exact, fold []Project
	for _, pr := range list {
		if pr.Name == name {
			exact = append(exact, pr)
		} else if strings.EqualFold(pr.Name, name) {
			fold = append(fold, pr)
		}
	}
	if len(exact) > 0 {
		return exact, nil
	}
	return fold, nil
}

func save(list []Project) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "projects-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
