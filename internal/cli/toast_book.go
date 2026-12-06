package cli

import "time"

// Balloon life (part 4, 9.3). Windows may hold a balloon back (Focus Assist, a queue of balloons); deleting the tray
// icon before a balloon was shown drops it, and on Windows 10 and 11 also drops its entry in the notification centre.
const (
	balloonShowWait = 30 * time.Second
	iconLinger      = 30 * time.Second
	iconMaxLife     = 2 * time.Minute
)

// Balloon events of the tray icon (NOTIFYICON_VERSION_4, the low word of lParam).
const (
	ninBalloonShow      = 0x402
	ninBalloonHide      = 0x403
	ninBalloonTimeout   = 0x404
	ninBalloonUserClick = 0x405
)

type balloon struct {
	body          string
	sent          time.Time
	shown, closed bool
}

// balloonBook follows the balloons of one tray icon: which ones Windows has shown and closed. It decides when the
// icon may go and when a waiting process may end. It has no Windows calls, so it is tested everywhere.
type balloonBook struct {
	list     []*balloon
	lastSent time.Time
}

func (b *balloonBook) sent(body string, now time.Time) {
	b.list = append(b.list, &balloon{body: body, sent: now})
	b.lastSent = now
}

// event applies one balloon message: a show marks the oldest unshown balloon, a timeout, click or hide closes the
// oldest shown one.
func (b *balloonBook) event(ev uint32) {
	switch ev {
	case ninBalloonShow:
		for _, x := range b.list {
			if !x.shown && !x.closed {
				x.shown = true
				return
			}
		}
	case ninBalloonTimeout, ninBalloonUserClick, ninBalloonHide:
		for _, x := range b.list {
			if x.shown && !x.closed {
				x.closed = true
				return
			}
		}
	}
}

// expire closes the balloons that Windows did not show within balloonShowWait and returns their bodies for the
// "not shown" note.
func (b *balloonBook) expire(now time.Time) []string {
	var lost []string
	for _, x := range b.list {
		if !x.shown && !x.closed && now.Sub(x.sent) >= balloonShowWait {
			x.closed = true
			lost = append(lost, x.body)
		}
	}
	return lost
}

func (b *balloonBook) allClosed() bool {
	for _, x := range b.list {
		if !x.closed {
			return false
		}
	}
	return true
}

// canRemoveIcon: every balloon closed and iconLinger passed since the last one, or iconMaxLife in any case.
func (b *balloonBook) canRemoveIcon(now time.Time) bool {
	since := now.Sub(b.lastSent)
	return (b.allClosed() && since >= iconLinger) || since >= iconMaxLife
}

func (b *balloonBook) reset() {
	b.list = nil
}
