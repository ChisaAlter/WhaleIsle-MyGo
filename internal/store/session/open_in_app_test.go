package session

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"whaleisle/internal/dsh"
)

type openInAppTestTransport func(*http.Request) (*http.Response, error)

func (f openInAppTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWorkspaceOpenInAppCapturedGestureDoesNotFollowNextSelection(t *testing.T) {
	type launch struct{ App, Path string }
	var got []launch
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "https://offline.invalid", Cookie: "fixture=captured"}, HTTP: &http.Client{Transport: openInAppTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/open-in-app/open" || r.Header.Get("Cookie") != "fixture=captured" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("wrong captured carrier: %s %s", r.Method, r.URL.Path)
		}
		var body launch
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		got = append(got, body)
		return &http.Response{StatusCode: 204, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}}
	s := New()
	s.Attach(client, nil)
	s.items = []Item{{SessionID: "A", Cwd: "C:/fixture/A"}, {SessionID: "B", Cwd: "C:/fixture/B"}}
	s.selectedID = "A"
	source := s.OpenInAppSource()
	if _, err := source.CaptureOpen("A", "C:/fixture/B", "vscode"); err == nil {
		t.Fatal("mismatched workspace admitted")
	}
	open, err := source.CaptureOpen("A", "C:/fixture/A", "vscode")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.selectSessionLocked("B")
	s.mu.Unlock()
	if err = open(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (launch{"vscode", "C:/fixture/A"}) {
		t.Fatalf("gesture redirected to next Session: %+v", got)
	}
	// A stale retained header cannot newly admit the old target.
	if _, err := source.CaptureOpen("A", "C:/fixture/A", "vscode"); err == nil {
		t.Fatal("old rendered Session admitted")
	}
	s.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: "https://next.invalid"}}, nil)
	if source.Current() {
		t.Fatal("captured Host survived replacement")
	}
	if err = open(context.Background()); err == nil || len(got) != 1 {
		t.Fatal("old POST was sent after Host replacement")
	}
}

func TestOpenInAppControllerPublishesCatalogAndDecodesIconOffUI(t *testing.T) {
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	pngBytes := pngBuf.Bytes()
	client := &dsh.Client{
		Endpoint: dsh.Endpoint{Origin: "https://offline.invalid"},
		HTTP: &http.Client{Transport: openInAppTestTransport(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/open-in-app/apps":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader(`{"apps":["unknown","vscode"]}`)),
					Request:    r,
				}, nil
			case "/open-in-app/icon/vscode":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{},
					Body:       io.NopCloser(bytes.NewReader(pngBytes)),
					Request:    r,
				}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
		})},
	}
	s := New()
	s.Attach(client, nil)

	iconDecoded := make(chan struct{}, 1)
	ctrl := NewOpenInAppController(
		"vscode",
		func(id string) bool { return id == "vscode" },
		func(data []byte) (any, error) {
			select {
			case iconDecoded <- struct{}{}:
			default:
			}
			return len(data), nil
		},
		nil,
	)
	defer ctrl.Close()

	ctrl.ObserveHost(s)
	select {
	case <-iconDecoded:
	case <-time.After(3 * time.Second):
		t.Fatal("icon decode did not run off UI thread")
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		v := ctrl.Published().Value
		if len(v.Apps) == 1 && v.Apps[0].ID == "vscode" && v.Apps[0].Icon == len(pngBytes) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("controller did not publish decoded icon: %+v", v)
		}
		time.Sleep(time.Millisecond)
	}
	if got := testing.AllocsPerRun(100, func() { _ = ctrl.Published() }); got != 0 {
		t.Fatalf("idle Published read allocated %v times", got)
	}
	view := ctrl.BeginView("C:/fixture/A", nil)
	if view.ViewPath != "C:/fixture/A" {
		t.Fatalf("BeginView did not record path: %+v", view)
	}
	ctrl.FinishFrame()
	if ctrl.Published().Value.ViewPath != "C:/fixture/A" {
		t.Fatal("rendered frame prematurely retired view")
	}
	ctrl.FinishFrame()
	if ctrl.Published().Value.ViewPath != "" {
		t.Fatal("unmounted frame did not retire view")
	}
}
