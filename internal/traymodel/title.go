package traymodel

// StatusTitle is the text of the menu-bar icon when the picture cannot be drawn (part 7, 3.2).
func StatusTitle(l Level) string {
	switch l {
	case LevelOK:
		return "SFTP"
	case LevelWarn:
		return "SFTP !"
	case LevelBad:
		return "SFTP !!"
	}
	return "SFTP -"
}
