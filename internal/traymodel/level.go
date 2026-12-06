// Package traymodel decides everything the tray shows: the icon level, the tooltip, the menu and what each menu
// item does. It is pure, so it is tested on every OS; the Win32 layer only draws what it returns.
package traymodel

import "sftpx/internal/proj"

type Level int

const (
	LevelNone Level = iota
	LevelOK
	LevelWarn
	LevelBad
)

func (l Level) String() string {
	switch l {
	case LevelOK:
		return "ok"
	case LevelWarn:
		return "warn"
	case LevelBad:
		return "bad"
	}
	return "none"
}

func (l Level) Word() string {
	switch l {
	case LevelOK:
		return "all running"
	case LevelWarn:
		return "some stopped"
	case LevelBad:
		return "problem"
	}
	return "no projects"
}

// Overall is the highest level of any project; an empty list is LevelNone.
func Overall(infos []proj.Info) Level {
	if len(infos) == 0 {
		return LevelNone
	}
	top := LevelOK
	for _, in := range infos {
		if l := levelOf(in); l > top {
			top = l
		}
	}
	return top
}

func levelOf(in proj.Info) Level {
	if in.State == "problem" || len(in.Conflicts) > 0 || len(in.Problems) > 0 || in.HeldDeletes > 0 {
		return LevelBad
	}
	if in.State != "running" || in.ModeReason != "" || len(in.Issues) > 0 {
		return LevelWarn
	}
	return LevelOK
}
