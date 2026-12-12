package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"whaleisle/internal/dsh"
	"whaleisle/internal/ui/i18n"
)

func writeWelcomeTestRPC(w http.ResponseWriter, rpcID string, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "server-response",
		"rpcId": rpcID,
		"result": map[string]any{
			"ok":    true,
			"value": value,
		},
	})
}

func TestWelcomeWindowSignInUsesLoopbackOriginAndClientMetadata(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })

	for _, tc := range []struct {
		name       string
		locale     string
		wantLocale string
	}{
		{name: "zh", locale: i18n.LocaleZH, wantLocale: "zh-CN"},
		{name: "en", locale: i18n.LocaleEN, wantLocale: "en-US"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i18n.SetLocale(tc.locale)
			var (
				mu             sync.Mutex
				gotOrigin      string
				gotLoginSource string
				gotVersion     string
				gotLocale      string
				rpcCalls       int
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					RPCID   string `json:"rpcId"`
					Method  string `json:"method"`
					Payload struct {
						Args map[string]any `json:"args"`
					} `json:"payload"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				if req.Method == "account/startSignIn" {
					mu.Lock()
					rpcCalls++
					gotOrigin, _ = req.Payload.Args["callbackOrigin"].(string)
					gotLoginSource, _ = req.Payload.Args["loginSource"].(string)
					if cm, ok := req.Payload.Args["client"].(map[string]any); ok {
						gotVersion, _ = cm["version"].(string)
						gotLocale, _ = cm["locale"].(string)
					}
					mu.Unlock()
					writeWelcomeTestRPC(w, req.RPCID, map[string]any{
						"attempt": map[string]any{
							"id":           "att-welcome",
							"phase":        "waiting-browser",
							"authorizeUrl": "https://platform.deepseek.com/oauth/authorize?state=welcome",
						},
					})
					return
				}
				writeWelcomeTestRPC(w, req.RPCID, map[string]any{})
			}))
			defer srv.Close()

			client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=tok"}}
			st := &mainState{dshClient: client}
			if !st.accountLogin.Begin() {
				t.Fatal("accountLogin.Begin failed")
			}
			var opened []string
			w := &welcomeWindow{}
			w.runSignIn(context.Background(), st, client, func(raw string) error {
				opened = append(opened, raw)
				return nil
			})

			mu.Lock()
			defer mu.Unlock()
			if rpcCalls != 1 {
				t.Fatalf("account/startSignIn calls = %d, want 1", rpcCalls)
			}
			if gotOrigin != srv.URL || strings.HasPrefix(gotOrigin, "whaleisle://") {
				t.Fatalf("callbackOrigin = %q, want loopback origin %q", gotOrigin, srv.URL)
			}
			if gotLoginSource != "desktop" {
				t.Fatalf("loginSource = %q, want desktop", gotLoginSource)
			}
			wantVersion := buildVersion
			if wantVersion == "" {
				wantVersion = "dev"
			}
			if gotVersion != wantVersion {
				t.Fatalf("client.version = %q, want %q", gotVersion, wantVersion)
			}
			if gotLocale != tc.wantLocale {
				t.Fatalf("client.locale = %q, want %q", gotLocale, tc.wantLocale)
			}
			if len(opened) != 1 || !strings.Contains(opened[0], "state=welcome") {
				t.Fatalf("opened authorization URLs = %v, want authorize URL", opened)
			}
		})
	}
}

func TestWelcomeWindowSignInRejectsCustomSchemeOrigin(t *testing.T) {
	called := 0
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "whaleisle://auth", Cookie: "session=tok"}}
	st := &mainState{dshClient: client}
	if !st.accountLogin.Begin() {
		t.Fatal("accountLogin.Begin failed")
	}
	w := &welcomeWindow{}
	w.runSignIn(context.Background(), st, client, func(string) error {
		called++
		return nil
	})
	if called != 0 {
		t.Fatalf("custom scheme origin opened browser %d times", called)
	}
	if snap := st.accountLogin.Snapshot(); snap.Error == "" {
		t.Fatal("expected callbackOrigin validation error for whaleisle://auth")
	}
}

func TestWelcomeWindowSignInIgnoresStaleHostReply(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID string `json:"rpcId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		close(entered)
		<-release
		writeWelcomeTestRPC(w, req.RPCID, map[string]any{
			"attempt": map[string]any{
				"id":           "att-stale",
				"phase":        "waiting-browser",
				"authorizeUrl": "https://platform.deepseek.com/oauth/authorize?state=stale",
			},
		})
	}))
	defer srv.Close()

	oldClient := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=old"}}
	newClient := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=new"}}
	st := &mainState{dshClient: oldClient}
	if !st.accountLogin.Begin() {
		t.Fatal("accountLogin.Begin failed")
	}
	opened := 0
	done := make(chan struct{})
	w := &welcomeWindow{}
	go func() {
		defer close(done)
		w.runSignIn(context.Background(), st, oldClient, func(string) error {
			opened++
			return nil
		})
	}()
	<-entered
	st.dshMu.Lock()
	st.dshClient = newClient
	st.dshMu.Unlock()
	close(release)
	<-done

	if opened != 0 {
		t.Fatalf("stale Host reply opened authorization browser %d times", opened)
	}
}
