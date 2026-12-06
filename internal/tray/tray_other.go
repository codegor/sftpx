//go:build !windows && !darwin

package tray

func Run(c Config) error { return ErrUnsupported }

func Acquire(id string) (func(), error) { return nil, ErrUnsupported }

func Exists(id string) bool { return false }

func Current(key, name string) (string, bool, error) { return "", false, ErrUnsupported }

func Install(key, name, data string) (string, string, error) { return "", "", ErrUnsupported }

func Uninstall(key, name string) (bool, error) { return false, ErrUnsupported }

func SwitchedOff(name string) bool { return false }
