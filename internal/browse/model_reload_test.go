package browse

import (
	"testing"

	"sftpx/internal/term"
)

func TestReloadClearsTheFilter(t *testing.T) {
	m := loadedModel(rootOf(3))
	m.Key(term.Key{Kind: term.KeyRune, Rune: '/'})
	m.Key(term.Key{Kind: term.KeyRune, Rune: 'f'})
	m.Key(term.Key{Kind: term.KeyEnter})
	if m.filter != "f" || m.filtering {
		t.Fatalf("setup: filter %q, filtering %v", m.filter, m.filtering)
	}
	cmds := m.Key(term.Key{Kind: term.KeyRune, Rune: 'r'})
	if m.filter != "" || m.filtering {
		t.Errorf("r kept the filter %q (filtering %v)", m.filter, m.filtering)
	}
	if len(cmds) != 1 || cmds[0].Op != "list" || cmds[0].Dir != "." {
		t.Errorf("r gave %+v, want one list of the folder", cmds)
	}
}
