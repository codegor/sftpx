package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"sftpx/internal/state"
)

func TestWaitStepRules(t *testing.T) {
	base := waitView{readOK: true, acked: true, timeout: 120 * time.Second, elapsed: time.Second}
	idle := state.WatchState{Idle: true}
	cases := []struct {
		name   string
		mutate func(v *waitView)
		done   bool
		reason string
	}{
		{"acked and idle is success", func(v *waitView) { v.ws = idle }, true, ""},
		{"not acked keeps waiting", func(v *waitView) { v.acked = false; v.ws = idle }, false, ""},
		{"not acked at the limit times out", func(v *waitView) { v.acked = false; v.elapsed = 120 * time.Second }, true, "timeout"},
		{"held deletes fail at once", func(v *waitView) { v.ws = state.WatchState{HeldDeletes: 2} }, true, "held_deletes"},
		{"conflict after the ack", func(v *waitView) { v.ws = state.WatchState{Idle: true, Conflicts: 1} }, true, "conflict"},
		{"permission problem after the ack", func(v *waitView) {
			v.ws = state.WatchState{Idle: true, Problems: []state.WatchProblem{{Kind: "permission", Path: "x"}}}
		}, true, "permission"},
		{"server problem after the ack", func(v *waitView) {
			v.ws = state.WatchState{Idle: true, Problems: []state.WatchProblem{{Kind: "server", Path: "x"}}}
		}, true, "server_error"},
		{"link problems never fail", func(v *waitView) {
			v.ws = state.WatchState{Idle: true, Problems: []state.WatchProblem{{Kind: "link", Path: "x"}}}
		}, true, ""},
		{"silent watch is not responding", func(v *waitView) { v.ws = idle; v.sinceUpdate = 31 * time.Second }, true, "not_responding"},
		{"reconnecting for 15 s loses the connection", func(v *waitView) {
			v.ws = state.WatchState{Connection: "reconnecting"}
			v.reconnFor = 15 * time.Second
		}, true, "connection_lost"},
		{"starting phase keeps waiting", func(v *waitView) { v.ws = state.WatchState{Phase: "list", PhaseN: 4210} }, false, ""},
		{"starting phase without progress for 45 s fails", func(v *waitView) {
			v.ws = state.WatchState{Phase: "list"}
			v.stalledFor = 45 * time.Second
		}, true, "not_responding"},
		{"unreadable state without progress fails", func(v *waitView) { v.readOK = false; v.stalledFor = 45 * time.Second }, true, "not_responding"},
		{"acked but still busy waits", func(v *waitView) { v.ws = state.WatchState{Pending: 3} }, false, ""},
		{"busy at the limit times out", func(v *waitView) { v.ws = state.WatchState{Pending: 3}; v.elapsed = 120 * time.Second }, true, "timeout"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := base
			c.mutate(&v)
			done, reason := waitStep(v)
			if done != c.done || reason != c.reason {
				t.Fatalf("waitStep = (%v, %q), want (%v, %q)", done, reason, c.done, c.reason)
			}
		})
	}
}

func TestWaitTextFixedWords(t *testing.T) {
	ok := waitText("", waitResult{SentFiles: 3}, state.WatchState{}, "")
	if ok != "synced: 3 file(s) sent, nothing pending" {
		t.Fatalf("success text: %q", ok)
	}
	if got := listPaths([]string{"a", "b", "c", "d", "e", "f", "g"}); got != "a, b, c, d, e, ... and 2 more" {
		t.Fatalf("list: %q", got)
	}
}

func TestOldDifferencesLine(t *testing.T) {
	if got := oldDifferencesLine(false, 214, 0); got != "all 214 files are the same on the server" {
		t.Fatal(got)
	}
	if got := oldDifferencesLine(false, 0, 1); got != "1 old difference is not sent; see: sftpx diff" {
		t.Fatal(got)
	}
	if got := oldDifferencesLine(false, 0, 12); got != "12 old differences are not sent; see: sftpx diff" {
		t.Fatal(got)
	}
	if got := oldDifferencesLine(true, 0, 0); !strings.HasPrefix(got, "the remote folder does not exist yet") {
		t.Fatal(got)
	}
}

func TestOneShotOutcomeRules(t *testing.T) {
	failed := func(kind, path, detail string) *jsonSyncResult {
		return &jsonSyncResult{Failed: []jsonSyncFail{{Path: path, Kind: kind, Detail: detail}}}
	}
	skipped := func(paths ...string) *jsonSyncPlan {
		p := &jsonSyncPlan{}
		for _, x := range paths {
			p.Skip = append(p.Skip, jsonSyncItem{Path: x})
		}
		return p
	}
	cases := []struct {
		name      string
		doc       jsonSyncDoc
		docErr    error
		code      int
		err       error
		ctxErr    error
		reason    string
		message   string
		sent      int
		problems  int
		conflicts string
	}{
		{
			name:    "sent files",
			doc:     jsonSyncDoc{Result: &jsonSyncResult{Sent: 3}},
			message: "synced: no watch is running; 3 file(s) sent once",
			sent:    3,
		},
		{
			name:    "nothing to send",
			doc:     jsonSyncDoc{Result: &jsonSyncResult{}},
			message: "synced: no watch is running; all files are already on the server",
		},
		{
			name:    "deadline wins over a clean result",
			doc:     jsonSyncDoc{Result: &jsonSyncResult{Sent: 1}},
			ctxErr:  context.DeadlineExceeded,
			code:    1,
			reason:  "timeout",
			message: "timed out after 7 s while sending the changes once; see: sftpx status",
		},
		{
			name:    "deadline wins over a failed file",
			doc:     jsonSyncDoc{Result: failed("permission", "a.txt", "x")},
			ctxErr:  context.DeadlineExceeded,
			reason:  "timeout",
			message: "timed out after 7 s while sending the changes once; see: sftpx status",
		},
		{
			name:     "permission",
			doc:      jsonSyncDoc{Result: failed("permission", "config/app.php", "owner root, you are alex")},
			code:     1,
			reason:   "permission",
			problems: 1,
			message:  "cannot sync: no permission on the server for config/app.php (owner root, you are alex); see: sftpx status",
		},
		{
			name:     "server refused one file",
			doc:      jsonSyncDoc{Result: failed("server", "a.txt", "disk full")},
			code:     1,
			reason:   "server_error",
			problems: 1,
			message:  "cannot sync: the server refused 1 file(s): a.txt (disk full); see: sftpx status",
		},
		{
			name:     "a failed file wins over a skipped one",
			doc:      jsonSyncDoc{Result: failed("server", "a.txt", "disk full"), Plan: skipped("b.txt")},
			code:     1,
			reason:   "server_error",
			problems: 1,
			message:  "cannot sync: the server refused 1 file(s): a.txt (disk full); see: sftpx status",
		},
		{
			name:      "newer on the server",
			doc:       jsonSyncDoc{Plan: skipped("n.txt", "m.txt")},
			code:      1,
			reason:    "newer_on_server",
			conflicts: "n.txt,m.txt",
			message:   "cannot sync: 2 file(s) are newer on the server or in conflict and were not sent: n.txt, m.txt; see: sftpx diff; sftpx up -f (local wins) or sftpx down (server wins)",
		},
		{
			name:    "upload error keeps its text",
			doc:     jsonSyncDoc{},
			code:    1,
			err:     errors.New("ssh: connect refused"),
			reason:  "upload_failed",
			message: "cannot sync: the upload failed: ssh: connect refused",
		},
		{
			name:    "exit 1 without an error text",
			doc:     jsonSyncDoc{Result: &jsonSyncResult{}},
			code:    1,
			reason:  "upload_failed",
			message: "cannot sync: the upload failed: see: sftpx status",
		},
		{
			name:    "no document back",
			docErr:  errors.New("invalid character 'x'"),
			reason:  "upload_failed",
			message: "cannot sync: the upload did not report its result; see: sftpx status",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := oneShotOutcome(c.doc, c.docErr, c.code, c.err, c.ctxErr, 7)
			if v.reason != c.reason || v.message != c.message || v.sent != c.sent {
				t.Fatalf("got reason %q sent %d message %q; want reason %q sent %d message %q",
					v.reason, v.sent, v.message, c.reason, c.sent, c.message)
			}
			if len(v.problems) != c.problems {
				t.Fatalf("problems %+v, want %d", v.problems, c.problems)
			}
			if got := strings.Join(v.conflicts, ","); got != c.conflicts {
				t.Fatalf("conflicts %q, want %q", got, c.conflicts)
			}
		})
	}
}

func TestWaitProgressAndInterruptTexts(t *testing.T) {
	if got := waitProgressText(state.WatchState{}, 2*time.Second); got != "waiting for the watch to confirm the sync (2 s) ..." {
		t.Fatalf("nothing pending: %q", got)
	}
	if got := waitProgressText(state.WatchState{Pending: 3}, 12*time.Second); got != "waiting: 3 change(s) not yet on the server (12 s) ..." {
		t.Fatalf("pending: %q", got)
	}
	if got := waitText("interrupted", waitResult{}, state.WatchState{}, ""); !strings.HasPrefix(got, "interrupted: ") {
		t.Fatalf("interrupted: %q", got)
	}
	if waitExit("interrupted") != 1 {
		t.Fatal("an interrupted wait exits 1")
	}
}
