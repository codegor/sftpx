package cli

import (
	"fmt"
	"time"
)

// agoText is the short age of a time stamp: "just now", "12 s ago", "3 min ago", "2 h ago", "yesterday", else the date.
func agoText(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < 5*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%d s ago", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	case d < 24*time.Hour && t.YearDay() == now.YearDay():
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	}
	y, m, day := now.AddDate(0, 0, -1).Date()
	ty, tm, tday := t.Date()
	if ty == y && tm == m && tday == day {
		return "yesterday"
	}
	return t.Format("2006-01-02")
}
