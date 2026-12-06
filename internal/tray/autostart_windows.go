//go:build windows

package tray

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

const startupApproved = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`

// Current reads the value name under the HKCU key; present is false when the key or the value is absent.
func Current(key, name string) (data string, present bool, err error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// Install writes the value; state is "installed", "changed" (old is the value it replaced) or "unchanged".
func Install(key, name, data string) (state, old string, err error) {
	cur, present, err := Current(key, name)
	if err != nil {
		return "", "", err
	}
	if present && cur == data {
		return "unchanged", "", nil
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return "", "", err
	}
	defer k.Close()
	if err := k.SetStringValue(name, data); err != nil {
		return "", "", err
	}
	if present {
		return "changed", cur, nil
	}
	return "installed", "", nil
}

// Uninstall deletes the value; removed is false when it was not there.
func Uninstall(key, name string) (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer k.Close()
	err = k.DeleteValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// SwitchedOff reports whether Windows has the entry name switched off in Task Manager (first byte 03).
func SwitchedOff(name string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, startupApproved, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	b, _, err := k.GetBinaryValue(name)
	return err == nil && len(b) > 0 && b[0] == 0x03
}
