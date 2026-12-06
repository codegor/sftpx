package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	testHost = "127.0.0.1:8123"
	testPath = `D:\work\shop`
)

type fakeBackend struct {
	projects []Project
	starts   []string
	stops    []string
	removes  []string
}

func (f *fakeBackend) Projects(time.Time) []Project { return f.projects }

func (f *fakeBackend) Start(path string) (bool, string) {
	f.starts = append(f.starts, path)
	return true, "started: shop (pid 1)"
}

func (f *fakeBackend) Stop(path string) (bool, string) {
	f.stops = append(f.stops, path)
	return true, "stopped: shop (pid 1)"
}

func (f *fakeBackend) Remove(path string) (bool, string) {
	f.removes = append(f.removes, path)
	return false, "the folder exists"
}

func (f *fakeBackend) Log(string, int) []string { return []string{"12:00:00 batch 1 done"} }

func newTestServer(t *testing.T) (*Server, *fakeBackend) {
	t.Helper()
	fb := &fakeBackend{projects: []Project{{Name: "shop", Path: testPath, State: "running"}}}
	srv, err := New(fb, testHost)
	if err != nil {
		t.Fatal(err)
	}
	return srv, fb
}

func send(srv *Server, host, method, target string, headers map[string]string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://"+host+target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestTokenIsRandomHex(t *testing.T) {
	a, _ := newTestServer(t)
	b, _ := newTestServer(t)
	if len(a.Token()) != 32 || a.Token() == b.Token() {
		t.Fatalf("tokens %q and %q: want 32 hex digits, different per run", a.Token(), b.Token())
	}
}

func TestTokenGatesEveryPath(t *testing.T) {
	srv, _ := newTestServer(t)
	tok := srv.Token()
	cases := []struct {
		name, target string
		want         int
	}{
		{"page", "/" + tok + "/", http.StatusOK},
		{"script", "/" + tok + "/app.js", http.StatusOK},
		{"style", "/" + tok + "/app.css", http.StatusOK},
		{"no slash redirects", "/" + tok, http.StatusTemporaryRedirect},
		{"wrong token", "/" + strings.Repeat("0", 32) + "/", http.StatusNotFound},
		{"token prefix", "/" + tok[:8] + "/", http.StatusNotFound},
		{"no token", "/", http.StatusNotFound},
		{"encoded slash", "/..%2f" + tok + "/", http.StatusNotFound},
		{"unknown route", "/" + tok + "/nope", http.StatusNotFound},
	}
	for _, c := range cases {
		rec := send(srv, testHost, http.MethodGet, c.target, nil, "")
		if rec.Code != c.want {
			t.Errorf("%s: status %d, want %d", c.name, rec.Code, c.want)
		}
		if c.want == http.StatusNotFound && rec.Body.Len() != 0 {
			t.Errorf("%s: a 404 must have an empty body, got %q", c.name, rec.Body.String())
		}
	}
}

func TestForeignHostOriginAndSiteAreRefused(t *testing.T) {
	srv, _ := newTestServer(t)
	page := "/" + srv.Token() + "/"
	cases := []struct {
		name    string
		host    string
		headers map[string]string
		want    int
	}{
		{"wrong host (DNS rebinding)", "evil.example", nil, http.StatusMisdirectedRequest},
		{"foreign origin", testHost, map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		{"cross-site fetch", testHost, map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"same-origin fetch", testHost, map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusOK},
	}
	for _, c := range cases {
		rec := send(srv, c.host, http.MethodGet, page, c.headers, "")
		if rec.Code != c.want {
			t.Errorf("%s: status %d, want %d", c.name, rec.Code, c.want)
		}
	}
}

func TestActionsNeedThePostHeaderAndAKnownPath(t *testing.T) {
	srv, fb := newTestServer(t)
	api := "/" + srv.Token() + "/api/start"
	body := `{"path": "` + strings.ReplaceAll(testPath, `\`, `\\`) + `"}`

	if rec := send(srv, testHost, http.MethodPost, api, nil, body); rec.Code != http.StatusForbidden {
		t.Errorf("POST without X-Sftpx: status %d, want 403", rec.Code)
	}
	hdr := map[string]string{"X-Sftpx": "1"}
	if rec := send(srv, testHost, http.MethodPost, api, hdr, `{"path": "C:\\other"}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path: status %d, want 404", rec.Code)
	}
	if len(fb.starts) != 0 {
		t.Fatal("the backend must not run for a path outside the registry")
	}
	rec := send(srv, testHost, http.MethodPost, api, hdr, body)
	if rec.Code != http.StatusOK || len(fb.starts) != 1 || fb.starts[0] != testPath {
		t.Fatalf("known path: status %d, starts %v", rec.Code, fb.starts)
	}
	var reply struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || !reply.OK || reply.Message == "" {
		t.Fatalf("reply %q: %v", rec.Body.String(), err)
	}
}

func TestMethodsAndBodyLimits(t *testing.T) {
	srv, _ := newTestServer(t)
	tok := srv.Token()
	hdr := map[string]string{"X-Sftpx": "1"}
	if rec := send(srv, testHost, http.MethodGet, "/"+tok+"/api/start", nil, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET api/start: status %d, want 405", rec.Code)
	}
	if rec := send(srv, testHost, http.MethodOptions, "/"+tok+"/api/projects", nil, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("OPTIONS: status %d, want 405", rec.Code)
	}
	big := `{"path": "` + strings.Repeat("x", 5<<10) + `"}`
	if rec := send(srv, testHost, http.MethodPost, "/"+tok+"/api/stop", hdr, big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("5 KiB body: status %d, want 413", rec.Code)
	}
	if rec := send(srv, testHost, http.MethodPost, "/"+tok+"/api/stop", hdr, "not json"); rec.Code != http.StatusBadRequest {
		t.Errorf("bad body: status %d, want 400", rec.Code)
	}
}

func TestEveryResponseHasTheSecurityHeaders(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := send(srv, testHost, http.MethodGet, "/"+srv.Token()+"/api/projects", nil, "")
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("headers: %v", rec.Header())
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("no CORS header may be sent")
	}
}

func TestProjectsAndLogJSON(t *testing.T) {
	srv, _ := newTestServer(t)
	tok := srv.Token()
	rec := send(srv, testHost, http.MethodGet, "/"+tok+"/api/projects", nil, "")
	var doc struct {
		Projects []map[string]any `json:"projects"`
		Summary  map[string]int   `json:"summary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Summary["total"] != 1 || doc.Summary["running"] != 1 || len(doc.Projects) != 1 {
		t.Fatalf("summary %v", doc.Summary)
	}
	for _, key := range []string{"conflicts", "problems", "issues", "logTail"} {
		if v, ok := doc.Projects[0][key].([]any); !ok || v == nil {
			t.Errorf("%s = %v: an empty list must be [], not null", key, doc.Projects[0][key])
		}
	}
	rec = send(srv, testHost, http.MethodGet, "/"+tok+"/api/log?path="+strings.ReplaceAll(testPath, `\`, `%5C`), nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "batch 1 done") {
		t.Fatalf("log: status %d %q", rec.Code, rec.Body.String())
	}
}

func TestEmbeddedPageHasNoInlineCodeOrExternalSources(t *testing.T) {
	for _, name := range []string{"assets/index.html", "assets/app.js", "assets/app.css"} {
		data, err := assets.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, bad := range []string{"innerHTML", "style=", "http://", "https://", "<script>"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s contains %q", name, bad)
			}
		}
	}
	page, _ := assets.ReadFile("assets/index.html")
	if !strings.Contains(string(page), `role="alert"`) || !strings.Contains(string(page), `role="status"`) {
		t.Error("the page needs a status and an alert live region")
	}
}
