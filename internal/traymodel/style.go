package traymodel

// Style is how a menu is written for its host: the Windows popup (part 6) or the native macOS NSMenu (part 7).
type Style int

const (
	StyleWin Style = iota
	StyleMac
)

type ItemKind int

const (
	KindSeparator ItemKind = iota
	KindSubmenu
	KindAction
	KindInfo
)

// KindOf tells a host how to draw an item. A greyed action is info: the Mac host gives it no action, so a click does nothing.
func KindOf(it Item) ItemKind {
	switch {
	case it.Sep:
		return KindSeparator
	case len(it.Sub) > 0:
		return KindSubmenu
	case it.ID != 0 && it.Action.Kind != ActNone && it.Enabled:
		return KindAction
	}
	return KindInfo
}

const macTextRunes = 100

// fitMacItems cuts every text of a Mac menu to macTextRunes; a native menu grows as wide as its longest line.
func fitMacItems(items []Item) []Item {
	for i := range items {
		items[i].Text = cutRunes(items[i].Text, macTextRunes)
		items[i].Sub = fitMacItems(items[i].Sub)
	}
	return items
}

func cutRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-3]) + "..."
}
