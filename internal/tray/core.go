package tray

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sftpx/internal/proj"
	"sftpx/internal/traymodel"
)

const (
	batchLimit   = 4
	balloonTitle = "SFTP for Claude Code"
)

// Question is a yes-or-no box: Windows shows Title and Detail as one text, macOS as an alert with two parts.
type Question struct{ Title, Detail, Yes string }

// Host is the platform half of the tray. The controller decides; the host draws and reports. The Post methods may be
// called from any goroutine and make the UI thread call the controller method named in the comment.
type Host interface {
	MenuStyle() traymodel.Style
	PostRefresh() // OnRefresh
	PostJob()     // OnJob
	PostQuit()    // OnQuit
	// UI thread only
	AddIcon(level traymodel.Level, tip string) bool
	ModifyIcon(level traymodel.Level, tip string, levelChanged, tipChanged bool) bool
	RemoveIcon()
	// Windows: no-op (the popup is built when it opens). Mac: inPlace false = no menu is open, swap in a new menu;
	// inPlace true = called from menuNeedsUpdate:, empty and refill the menu that is about to open.
	MenuChanged(m *traymodel.Menu, inPlace bool)
	ShowBalloon(text string, warn bool) bool
	Confirm(q Question) bool
	Quit()
}

type controller struct {
	cfg       Config
	host      Host
	pending   atomic.Pointer[traymodel.Menu]
	shown     *traymodel.Menu
	opened    *traymodel.Menu
	itemsKey  string
	dirty     bool
	menuOpen  bool
	hasIcon   bool
	lastLevel traymodel.Level
	lastTip   string
	iconAdds  int
	busy      busyMarks
	qmu       sync.Mutex
	queue     []balloon
	shownTxt  []string
	dumpKey   string
	wake      chan struct{}
	stop      chan struct{}
	stopOnce  sync.Once
	omu       sync.Mutex
	once      map[string]bool
}

func newController(c Config, h Host) *controller {
	if c.Logf == nil {
		c.Logf = Logf
	}
	if c.Interval <= 0 {
		c.Interval = 2 * time.Second
	}
	return &controller{cfg: c, host: h, wake: make(chan struct{}, 1), stop: make(chan struct{}),
		once: map[string]bool{}, shownTxt: []string{}}
}

// Start runs on the UI thread: the first snapshot, the icon, the dump, then the restart and the worker.
func (c *controller) Start() {
	now := time.Now()
	infos, _ := c.snapshot(now)
	m := c.build(infos, now)
	c.pending.Store(&m)
	c.shown = &m
	c.itemsKey = itemsKey(m)
	if c.addIcon(m) {
		c.host.MenuChanged(&m, false)
	}
	c.writeDump(m)
	go c.startup(infos)
	go c.worker()
}

// OnRefresh runs on the UI thread when the worker has a new menu. The icon and the tooltip change only when they did.
func (c *controller) OnRefresh() {
	m := c.pending.Load()
	if m == nil {
		return
	}
	c.shown = m
	key := itemsKey(*m)
	itemsChanged := key != c.itemsKey
	c.itemsKey = key
	iconAdded := false
	if c.hasIcon {
		c.updateIcon(*m)
	} else {
		iconAdded = c.addIcon(*m)
	}
	if itemsChanged || iconAdded {
		if c.menuOpen {
			c.dirty = true
		} else {
			c.host.MenuChanged(m, false)
		}
	}
	c.flushBalloons()
	c.writeDump(*m)
	c.runCmdFile()
}

// OnJob runs on the UI thread: the queued balloons go out.
func (c *controller) OnJob() {
	c.flushBalloons()
}

// OnQuit runs on the UI thread: a signal or a request to end the tray.
func (c *controller) OnQuit() {
	c.host.Quit()
}

func (c *controller) Shown() *traymodel.Menu {
	return c.shown
}

// Dispatch runs the action of a menu item on the UI thread; it acts on the menu that is shown now.
func (c *controller) Dispatch(act traymodel.Action) {
	c.dispatchOn(c.shown, act)
}

// IconLost runs on the UI thread when the shell forgot the icon (Windows TaskbarCreated): the icon is added again.
func (c *controller) IconLost() {
	c.hasIcon = false
	c.addIcon(*c.shown)
	c.writeDump(*c.shown)
}

// MenuOpening, MenuClosed, MenuNeedsUpdate are the Mac menu protocol: a menu that is open is never edited.
func (c *controller) MenuOpening() {
	c.menuOpen = true
	c.opened = c.shown
}

func (c *controller) MenuClosed() {
	c.menuOpen = false
}

func (c *controller) MenuNeedsUpdate() {
	if c.dirty && c.shown != nil {
		c.host.MenuChanged(c.shown, true)
		c.dirty = false
	}
}

// Choose runs the item the user clicked. The id is looked up in the menu that was open, so a refresh that moved the
// rows does not change which project the click acts on.
func (c *controller) Choose(id int) {
	for _, m := range []*traymodel.Menu{c.opened, c.shown} {
		if m == nil {
			continue
		}
		if act, ok := m.Find(id); ok {
			c.dispatchOn(m, act)
			return
		}
	}
}

// Close stops the worker. It is safe to call more than once.
func (c *controller) Close() {
	c.stopOnce.Do(func() { close(c.stop) })
}

func (c *controller) dispatchOn(menu *traymodel.Menu, act traymodel.Action) {
	if menu == nil {
		return
	}
	switch act.Kind {
	case traymodel.ActStart:
		c.goOne(act.Path, "starting", c.startOne)
	case traymodel.ActStop:
		c.goOne(act.Path, "stopping", c.stopOne)
	case traymodel.ActStartAll:
		c.goBatch("Start all", menu.StartAll, c.startOne, "starting", batchLimit)
	case traymodel.ActStopAll:
		c.stopAll(menu)
	case traymodel.ActDashboard:
		go c.openDashboard()
	case traymodel.ActOpenLog:
		go c.openLog(act.Path)
	case traymodel.ActExit:
		c.host.Quit()
	}
}

func (c *controller) stopAll(menu *traymodel.Menu) {
	paths := append([]string(nil), menu.StopAll...)
	if len(paths) == 0 {
		return
	}
	if !c.cfg.AssumeYes {
		q := Question{
			Title:  fmt.Sprintf("Stop %d running watch(es)?", len(paths)),
			Detail: "Changes you make while they are stopped are not sent.",
			Yes:    "Stop",
		}
		if !c.host.Confirm(q) {
			return
		}
	}
	c.goBatch("Stop all", paths, c.stopOne, "stopping", len(paths))
}

func (c *controller) logOnce(key, format string, args ...any) {
	c.omu.Lock()
	defer c.omu.Unlock()
	if !c.once[key] {
		c.once[key] = true
		c.cfg.Logf(format, args...)
	}
}

func (c *controller) snapshot(now time.Time) (infos []proj.Info, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			c.logOnce("snapshot", "project snapshot failed: %v\n%s", r, debug.Stack())
			ok = false
		}
	}()
	return c.cfg.Source.Snapshot(now), true
}

func (c *controller) build(infos []proj.Info, now time.Time) traymodel.Menu {
	return traymodel.Build(traymodel.Input{Infos: infos, Now: now, Busy: c.busy.snapshot(), Ago: c.cfg.Ago,
		HasLog: c.cfg.Actions.HasLog, Style: c.host.MenuStyle()})
}

func itemsKey(m traymodel.Menu) string {
	b, _ := json.Marshal(m.Items)
	return string(b)
}

// worker reads the project states every Interval (or when an action asks) and hands the menu to the UI thread.
func (c *controller) worker() {
	t := time.NewTicker(c.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-t.C:
		case <-c.wake:
		}
		now := time.Now()
		infos, ok := c.snapshot(now)
		if !ok {
			continue
		}
		m := c.build(infos, now)
		c.pending.Store(&m)
		c.host.PostRefresh()
	}
}

// startup runs once, with the first snapshot: the watches that a reboot left with a stale lock are started again.
func (c *controller) startup(infos []proj.Info) {
	if !c.cfg.Restart {
		if hint := traymodel.RestartHint(infos); hint != "" {
			c.queueBalloon(hint, false)
		}
		return
	}
	paths := traymodel.RestartTargets(infos)
	if len(paths) == 0 {
		return
	}
	c.goBatch("Restart", paths, c.startOne, "starting", batchLimit)
}

func (c *controller) startOne(path string) Result {
	return c.cfg.Actions.Start(path)
}

func (c *controller) stopOne(path string) Result {
	return c.cfg.Actions.Stop(path)
}

// goOne runs one action in its own goroutine, never on the UI thread.
func (c *controller) goOne(path, word string, f func(string) Result) {
	go func() {
		c.busy.set(path, word)
		r := f(path)
		c.busy.clear(path)
		if !r.OK {
			c.logFailure(word, r)
			c.queueBalloon(failText(word, r), true)
		}
		c.done()
	}()
}

// goBatch runs f on every path (limit at a time) and ends with one balloon: a failure always, a Restart always.
func (c *controller) goBatch(kind string, paths []string, f func(string) Result, word string, limit int) {
	if len(paths) == 0 {
		return
	}
	go func() {
		for _, p := range paths {
			c.busy.set(p, word)
		}
		results := runBatch(paths, limit, func(p string) Result {
			r := f(p)
			c.busy.clear(p)
			return r
		})
		text, failed := traymodel.BatchSummary(kind, results)
		for _, r := range results {
			if !r.OK {
				c.logFailure(word, r)
			}
		}
		if kind == "Restart" {
			ok := 0
			for _, r := range results {
				if r.OK {
					ok++
				}
			}
			line := fmt.Sprintf("restart: %d started", ok)
			if failed {
				line += fmt.Sprintf(", %d failed", len(results)-ok)
			}
			c.cfg.Logf("%s", line)
		}
		if failed || kind == "Restart" {
			c.queueBalloon(text, failed)
		}
		c.done()
	}()
}

func (c *controller) logFailure(word string, r Result) {
	c.cfg.Logf("%s failed: %s: %s", word, r.Name, r.Message)
}

// failText is the balloon of a failed single action: a failed start names the project.
func failText(word string, r Result) string {
	if word == "starting" {
		return fmt.Sprintf("could not start %s: %s", r.Name, r.Message)
	}
	return r.Message
}

// done tells the UI thread and the worker that an action ended.
func (c *controller) done() {
	c.host.PostJob()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *controller) queueBalloon(text string, warn bool) {
	c.qmu.Lock()
	c.queue = append(c.queue, balloon{text: text, warn: warn})
	c.qmu.Unlock()
	c.host.PostJob()
}

// flushBalloons shows the queued balloons; they wait while the icon is not in the notification area.
func (c *controller) flushBalloons() {
	if !c.hasIcon {
		return
	}
	c.qmu.Lock()
	queue := c.queue
	c.queue = nil
	c.qmu.Unlock()
	for _, b := range queue {
		c.showBalloon(b)
	}
}

func (c *controller) showBalloon(b balloon) {
	if !c.host.ShowBalloon(b.text, b.warn) {
		c.cfg.Logf("could not show a balloon: %s", b.text)
		return
	}
	c.shownTxt = append(c.shownTxt, b.text)
	c.writeDump(*c.shown)
}

// addIcon puts the icon in the notification area. It fails while the shell has no notification area (sign-in, or the
// menu bar is not ready); the worker then asks again every refresh.
func (c *controller) addIcon(m traymodel.Menu) bool {
	if !c.host.AddIcon(m.Level, m.Tooltip) {
		c.logOnce("notify-add", "the notification area is not ready; the tray retries every %s", c.cfg.Interval)
		return false
	}
	c.hasIcon = true
	c.iconAdds++
	c.lastLevel = m.Level
	c.lastTip = m.Tooltip
	return true
}

func (c *controller) updateIcon(m traymodel.Menu) {
	levelChanged := m.Level != c.lastLevel
	tipChanged := m.Tooltip != c.lastTip
	if !levelChanged && !tipChanged {
		return
	}
	if c.host.ModifyIcon(m.Level, m.Tooltip, levelChanged, tipChanged) {
		c.lastLevel = m.Level
		c.lastTip = m.Tooltip
	}
}

// writeDump is the test hook of part 6, 3.5: the model, the icon adds and the balloons, written when any of them changed.
func (c *controller) writeDump(m traymodel.Menu) {
	if c.cfg.DumpPath == "" {
		return
	}
	base := m.Dump()
	key := fmt.Sprintf("%s|%d|%d", base, c.iconAdds, len(c.shownTxt))
	if key == c.dumpKey {
		return
	}
	c.dumpKey = key
	doc := map[string]any{}
	if err := json.Unmarshal(base, &doc); err != nil {
		return
	}
	doc["iconAdds"] = c.iconAdds
	doc["balloons"] = c.shownTxt
	doc["updated"] = time.Now().Format(time.RFC3339)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return
	}
	tmp := c.cfg.DumpPath + ".tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return
	}
	os.Rename(tmp, c.cfg.DumpPath)
}

// runCmdFile is the test hook of part 7, 13: a file of "choose <id>" lines, read on each refresh and then removed.
func (c *controller) runCmdFile() {
	if c.cfg.CmdFile == "" {
		return
	}
	b, err := os.ReadFile(c.cfg.CmdFile)
	if err != nil {
		return
	}
	os.Remove(c.cfg.CmdFile)
	for _, line := range strings.Split(string(b), "\n") {
		var id int
		if n, _ := fmt.Sscanf(strings.TrimSpace(line), "choose %d", &id); n == 1 {
			c.Choose(id)
		}
	}
}

func (c *controller) openDashboard() {
	if err := c.cfg.Actions.OpenDashboard(); err != nil {
		c.queueBalloon("could not open the dashboard: "+err.Error(), true)
	}
	c.done()
}

func (c *controller) openLog(path string) {
	if err := c.cfg.Actions.OpenLog(path); err != nil {
		c.queueBalloon("could not open the log: "+err.Error(), true)
	}
	c.done()
}
