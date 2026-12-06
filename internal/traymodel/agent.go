package traymodel

import (
	"path"
	"strings"
)

const (
	AgentLabel = "com.sftpx.tray"
	AgentFile  = AgentLabel + ".plist"
)

// AgentPath is the LaunchAgent file of the user whose home folder is home (part 7, 7).
func AgentPath(home string) string {
	return path.Join(home, "Library", "LaunchAgents", AgentFile)
}

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")

// AgentPlist is the LaunchAgent that runs the tray at every login. SFTPX_TRAY_CHILD=1 makes launchd's job the tray
// itself; there is no KeepAlive, so Exit stays ended.
func AgentPlist(exe string) []byte {
	x := xmlEscaper.Replace(exe)
	lines := []string{
		`<?xml version="1.0" encoding="UTF-8"?>`,
		`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">`,
		`<plist version="1.0">`,
		`<dict>`,
		"\t<key>Label</key>",
		"\t<string>" + AgentLabel + "</string>",
		"\t<key>ProgramArguments</key>",
		"\t<array>",
		"\t\t<string>" + x + "</string>",
		"\t\t<string>tray</string>",
		"\t</array>",
		"\t<key>EnvironmentVariables</key>",
		"\t<dict>",
		"\t\t<key>SFTPX_TRAY_CHILD</key>",
		"\t\t<string>1</string>",
		"\t</dict>",
		"\t<key>RunAtLoad</key>",
		"\t<true/>",
		"\t<key>ProcessType</key>",
		"\t<string>Interactive</string>",
		"\t<key>LimitLoadToSessionType</key>",
		"\t<string>Aqua</string>",
		`</dict>`,
		`</plist>`,
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}
