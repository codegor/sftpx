// Package ui serves the local dashboard of `sftpx ui`: one page, a JSON API, and the random token that guards both
// (part 4, section 7.5). It never runs a command itself; the Backend does that.
package ui

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sftpx/internal/state"
)

//go:embed assets
var assets embed.FS

const (
	maxBody     = 4 << 10
	maxLogLines = 500
	csp         = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

// Project is one row of the dashboard: the `ps --json` fields plus the last log lines (part 4, 7.4 and 7.5.2).
type Project struct {
	Name        string               `json:"name"`
	Path        string               `json:"path"`
	State       string               `json:"state"`
	StateNote   string               `json:"stateNote"`
	Mode        string               `json:"mode"`
	ModeReason  string               `json:"modeReason"`
	Remote      string               `json:"remote"`
	PID         int                  `json:"pid"`
	Connection  string               `json:"connection"`
	LastSync    string               `json:"lastSync"`
	LastSyncAgo string               `json:"lastSyncAgo"`
	Pending     int                  `json:"pending"`
	HeldDeletes int                  `json:"heldDeletes"`
	Conflicts   []string             `json:"conflicts"`
	Problems    []state.WatchProblem `json:"problems"`
	Issues      []string             `json:"issues"`
	LogTail     []string             `json:"logTail"`
}

// Backend is what the API calls. cli implements it with the proj package; the tests use a fake.
type Backend interface {
	Projects(now time.Time) []Project
	Start(path string) (ok bool, message string)
	Stop(path string) (ok bool, message string)
	Remove(path string) (ok bool, message string)
	Log(path string, n int) []string
}

// Server is the HTTP handler. Host is the one address the Host header may name ("127.0.0.1:<port>").
type Server struct {
	b     Backend
	token string
	host  string
	now   func() time.Time
}

// New makes a server with a new random token (16 bytes from crypto/rand, 32 hex digits).
func New(b Backend, host string) (*Server, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	return &Server{b: b, token: hex.EncodeToString(raw), host: host, now: time.Now}, nil
}

// Token is the first path segment that every URL of the dashboard starts with.
func (s *Server) Token() string { return s.token }

// SetClock replaces the time source (tests).
func (s *Server) SetClock(now func() time.Time) { s.now = now }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", csp)
	if r.Host != s.host {
		w.WriteHeader(http.StatusMisdirectedRequest)
		return
	}
	if origin, ok := r.Header["Origin"]; ok && (len(origin) != 1 || origin[0] != "http://"+s.host) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	seg, tail, slash := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if subtle.ConstantTimeCompare([]byte(seg), []byte(s.token)) != 1 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !slash {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		http.Redirect(w, r, "/"+s.token+"/", http.StatusTemporaryRedirect)
		return
	}
	s.route(w, r, "/"+tail)
}

func (s *Server) route(w http.ResponseWriter, r *http.Request, p string) {
	switch p {
	case "/":
		s.static(w, r, "index.html", "text/html; charset=utf-8")
	case "/app.js":
		s.static(w, r, "app.js", "text/javascript; charset=utf-8")
	case "/app.css":
		s.static(w, r, "app.css", "text/css; charset=utf-8")
	case "/api/projects":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.projects(w)
	case "/api/log":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.logLines(w, r)
	case "/api/start":
		s.action(w, r, s.b.Start)
	case "/api/stop":
		s.action(w, r, s.b.Stop)
	case "/api/remove":
		s.action(w, r, s.b.Remove)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *Server) static(w http.ResponseWriter, r *http.Request, name, ctype string) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := assets.ReadFile("assets/" + name)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Write(data)
}

func (s *Server) projects(w http.ResponseWriter) {
	now := s.now()
	list := s.b.Projects(now)
	counts := map[string]int{"total": len(list), "running": 0, "stopped": 0, "problem": 0, "missing": 0, "starting": 0}
	for i := range list {
		p := &list[i]
		if p.Conflicts == nil {
			p.Conflicts = []string{}
		}
		if p.Problems == nil {
			p.Problems = []state.WatchProblem{}
		}
		if p.Issues == nil {
			p.Issues = []string{}
		}
		if p.LogTail == nil {
			p.LogTail = []string{}
		}
		counts[p.State]++
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": list, "summary": counts, "now": now.Format(time.RFC3339)})
}

func (s *Server) logLines(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if !s.known(path) {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "message": "not in the project list"})
		return
	}
	n := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("n")); err == nil && v > 0 {
		n = min(v, maxLogLines)
	}
	lines := s.b.Log(path, n)
	if lines == nil {
		lines = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
}

// action handles a POST: it needs the X-Sftpx header (a cross-site page cannot set it without a preflight, which
// this server never grants) and a path that is in the project list.
func (s *Server) action(w http.ResponseWriter, r *http.Request, fn func(string) (bool, string)) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("X-Sftpx") != "1" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "cannot read the request"})
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": `the body must be {"path": "<project folder>"}`})
		return
	}
	if !s.known(req.Path) {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "message": "not in the project list"})
		return
	}
	ok, msg := fn(req.Path)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "message": msg})
}

func (s *Server) known(path string) bool {
	if path == "" {
		return false
	}
	for _, p := range s.b.Projects(s.now()) {
		if p.Path == path {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
