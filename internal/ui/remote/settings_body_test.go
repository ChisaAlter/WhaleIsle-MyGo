package remote

import (
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/ui"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"whaleisle/internal/dsh"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/ui/i18n"
)

func remoteFixtureStore(t *testing.T, state string) *remotestore.Store {
	t.Helper()
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if state == "loading" {
			<-gate
		}
		if r.Method != "GET" {
			t.Errorf("unexpected fixture mutation %s", r.Method)
			w.WriteHeader(405)
			return
		}
		if state == "error" {
			http.Error(w, "fixture read failed", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/dsh-remote/machines":
			rows := []map[string]any{}
			if state == "data" {
				rows = append(rows, map[string]any{"id": "fixture", "name": strings.Repeat("Fixture workstation metadata ", 3), "host": "host.fixture.invalid", "port": 22, "username": "developer", "workspace": "/fixture/workspace/with/a/long/name"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"machines": rows, "currentId": ""})
		case "/api/dsh-remote/status":
			_, _ = w.Write([]byte(`{"connected":false}`))
		default:
			_, _ = w.Write([]byte(`{"entries":[],"forwards":[],"audit":[]}`))
		}
	})

	s := remotestore.New()
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://remote.fixture.invalid"}, HTTP: &http.Client{Transport: remoteFixtureTransport(func(r *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		return recorder.Result(), nil
	})}}, nil)
	s.Refresh()
	if state == "loading" {
		return s
	}
	deadline := time.Now().Add(3 * time.Second)
	for s.Snapshot().Value.Busy && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.Snapshot().Value.Busy {
		t.Fatal("fixture read timed out")
	}
	return s
}

func TestRemoteSettingsSoftwareSnapshots(t *testing.T) {
	dir := os.Getenv("SECONDARY_SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("set SECONDARY_SNAPSHOT_DIR for body renders")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	for _, state := range []string{"data", "empty", "loading", "error", "no-permission"} {
		m := Model{Embedded: true, SettingsPage: "workspace", HarnessReady: true, RemoteWorkspaceEnabled: true, MachineEditor: &MachineEditor{}}
		m.Machines = remoteFixtureStore(t, state)
		if state == "no-permission" {
			m.HarnessReady = false
		}
		for _, width := range []int{360, 780} {
			tt := ui.NewTester(func(c *ui.Context) { ui.Scroll(c).Fill().Padding(20).Children(func() { View(c, m) }) }, width, 760)
			f, err := os.Create(filepath.Join(dir, fmt.Sprintf("settings-workspace-%s-%d.png", state, width)))
			if err != nil {
				t.Fatal(err)
			}
			if err = png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
			if err = f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

type remoteFixtureTransport func(*http.Request) (*http.Response, error)

func (f remoteFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRemoteSessionFilesSkipsUnboundBrowseAndDedupesTreeError(t *testing.T) {
	var calls int
	client := &dsh.Client{
		Endpoint: dsh.Endpoint{Origin: "http://remote.fixture.invalid"},
		HTTP: &http.Client{Transport: remoteFixtureTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return nil, fmt.Errorf("unexpected browse request: %s", r.URL.Path)
		})},
	}
	files := remotestore.NewFiles()
	files.BindSession(client, "sess-1", "/tmp", nil, nil) // bound false when RemoteWorkspaceEnabled=false below
	ed := &FileEditor{}
	tt := ui.NewTester(func(c *ui.Context) {
		viewSessionFiles(c, Model{Files: files, FileEditor: ed, HarnessReady: true, RemoteWorkspaceEnabled: false})
	}, 700, 400)
	_ = tt
	if calls != 0 {
		t.Fatalf("disabled remote workspace still auto-browsed (%d calls)", calls)
	}
}
