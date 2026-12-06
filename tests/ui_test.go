package tests

import (
	"encoding/json"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var dashboardLine = regexp.MustCompile(`dashboard: (http://\S+)`)

// startUI runs "sftpx ui --no-open" in the project and returns the process and its dashboard address (with token).
func startUI(t *testing.T, s sandbox) (*watcher, string) {
	t.Helper()
	cmd := exec.Command(binPath, "ui", "--no-open")
	cmd.Dir = s.proj
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SFTPX_FAKE_REMOTE=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+s.home, "USERPROFILE="+s.home, "SFTPX_FAKE_REMOTE=1")
	setProcAttr(cmd)
	w := &watcher{s: s, cmd: cmd, out: &lockedBuf{}, errb: &lockedBuf{}, done: make(chan struct{})}
	cmd.Stdout = w.out
	cmd.Stderr = w.errb
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		err := cmd.Wait()
		if e, ok := err.(*exec.ExitError); ok {
			w.code = e.ExitCode()
		}
		close(w.done)
	}()
	t.Cleanup(func() {
		select {
		case <-w.done:
		default:
			cmd.Process.Kill()
			select {
			case <-w.done:
			case <-time.After(10 * time.Second):
			}
		}
	})
	var url string
	eventually(t, 20*time.Second, "the dashboard prints its address", func() bool {
		m := dashboardLine.FindStringSubmatch(w.out.String())
		if m != nil {
			url = m[1]
		}
		return m != nil
	}, w.text)
	return w, url
}

type uiProjects struct {
	Projects []struct {
		Name  string `json:"name"`
		State string `json:"state"`
	} `json:"projects"`
	Summary map[string]int `json:"summary"`
}

// TestUiServesOnlyWithTheToken: the dashboard serves its page and its project list only under the token in the
// address; a wrong or missing token, a foreign Host, a foreign Origin and a POST without the header are refused.
func TestUiServesOnlyWithTheToken(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	stopWatchOnCleanup(t, s)
	_, address := startUI(t, s)
	u, err := neturl.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Trim(u.Path, "/")
	if len(token) != 32 {
		t.Fatalf("token %q is not 32 hex digits", token)
	}
	base := "http://" + u.Host
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	do := func(req *http.Request) (int, string) {
		t.Helper()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	get := func(path string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, base+path, nil)
		return do(req)
	}

	if code, body := get("/" + token + "/"); code != 200 || !strings.Contains(body, "<title>") {
		t.Fatalf("the page with the token: %d\n%s", code, body)
	}
	if code, _ := get("/" + token + "/app.js"); code != 200 {
		t.Fatalf("app.js with the token: %d", code)
	}
	if code, _ := get("/"); code != 404 {
		t.Fatalf("no token: %d, want 404", code)
	}
	if code, _ := get("/00000000000000000000000000000000/"); code != 404 {
		t.Fatalf("wrong token: %d, want 404", code)
	}
	if code, _ := get("/" + token + "/api/projects"); code != 200 {
		t.Fatalf("api/projects with the token: %d", code)
	}
	if code, _ := get("/api/projects"); code != 404 {
		t.Fatalf("api/projects without the token: %d, want 404", code)
	}

	_, listing := get("/" + token + "/api/projects")
	var doc uiProjects
	if err := json.Unmarshal([]byte(listing), &doc); err != nil {
		t.Fatalf("api/projects is not JSON: %v\n%s", err, listing)
	}
	if len(doc.Projects) != 1 || doc.Projects[0].Name != "proj" || doc.Projects[0].State != "stopped" || doc.Summary["total"] != 1 {
		t.Fatalf("project list %+v", doc)
	}

	foreignHost, _ := http.NewRequest(http.MethodGet, base+"/"+token+"/", nil)
	foreignHost.Host = "evil.example"
	if code, _ := do(foreignHost); code != 421 {
		t.Fatalf("foreign Host: %d, want 421", code)
	}

	post := func(origin string, withHeader bool) int {
		payload, err := json.Marshal(map[string]string{"path": s.proj})
		if err != nil {
			t.Fatal(err)
		}
		req, _ := http.NewRequest(http.MethodPost, base+"/"+token+"/api/start", strings.NewReader(string(payload)))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if withHeader {
			req.Header.Set("X-Sftpx", "1")
		}
		code, _ := do(req)
		return code
	}
	if code := post("http://evil.example", true); code != 403 {
		t.Fatalf("POST with a foreign Origin: %d, want 403", code)
	}
	if code := post("", false); code != 403 {
		t.Fatalf("POST without X-Sftpx: %d, want 403", code)
	}
	if code := post("http://"+u.Host, false); code != 403 {
		t.Fatalf("POST with the own Origin but without X-Sftpx: %d, want 403", code)
	}
	if got := fileText(filepath.Join(s.proj, ".sftpx", "lock", "pid")); got != "" {
		t.Fatalf("a refused POST started a watch with pid %q", got)
	}
}
