package term

import "testing"

func TestParseSttySize(t *testing.T) {
	if r, c, ok := parseSttySize("24 80\n"); !ok || r != 24 || c != 80 {
		t.Fatalf("got %d %d %v", r, c, ok)
	}
	for _, bad := range []string{"", "24", "24 80 1", "x 80", "0 80", "-3 80", "24 0"} {
		if _, _, ok := parseSttySize(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseSttyFlags(t *testing.T) {
	raw := "speed 38400 baud; rows 24; columns 80;\nisig -icanon -iexten -echo echoe -echok -ixon -icrnl\n"
	if !parseSttyFlags(raw) {
		t.Error("-icanon -echo listing is not raw")
	}
	cooked := "speed 38400 baud; rows 24; columns 80;\nisig icanon iexten echo echoe -echok -ixon icrnl\n"
	if parseSttyFlags(cooked) {
		t.Error("cooked listing is raw")
	}
	if parseSttyFlags("-icanon echo") {
		t.Error("echo on is raw")
	}
	if parseSttyFlags("icanon -echo") {
		t.Error("icanon on is raw")
	}
}
