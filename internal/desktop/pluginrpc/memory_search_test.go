package pluginrpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestFilterLoadedMemoryFindsOnlyRealLoadedMatches(t *testing.T) {
	entries := []MemorySearchHit{
		{Track: "bot", Text: "记得每天喝美式咖啡"},
		{Track: "user", Text: "喜欢安静的工作环境"},
	}
	hits := FilterLoadedMemory("咖啡", entries)
	if len(hits) != 1 || hits[0].Track != "bot" || hits[0].Text != "记得每天喝美式咖啡" {
		t.Fatalf("hits = %#v", hits)
	}
	if hits := FilterLoadedMemory("Coffee", entries); len(hits) != 0 {
		t.Fatalf("invented an English hit in a Chinese-only corpus: %#v", hits)
	}
	if hits := FilterLoadedMemory(" \t\n", entries); len(hits) != 0 {
		t.Fatalf("empty query produced hits: %#v", hits)
	}
	if hits := FilterLoadedMemory("安静", entries); len(hits) != 1 || hits[0].Text == entries[0].Text {
		t.Fatalf("wrong track matched: %#v", hits)
	}
}

func TestMemoryDocumentEntriesAndDshbotEntriesUseSharedMatcher(t *testing.T) {
	document := "\n- 早上喝水\n\n普通一行：记得每天喝美式咖啡\r\n- 睡前复盘\r"
	entries := MemoryDocumentEntries(document)
	hits := FilterLoadedMemory("咖啡", entries)
	if len(hits) != 1 || hits[0].Text != "普通一行：记得每天喝美式咖啡" {
		t.Fatalf("document hits = %#v", hits)
	}
	memory := DshbotMemoryResult{Bot: DshbotMemoryTrack{Entries: []string{"bot fact"}}, User: DshbotMemoryTrack{Entries: []string{"user fact"}}}
	entries = DshbotMemorySearchEntries(memory)
	hits = FilterLoadedMemory("USER", entries)
	if len(hits) != 1 || hits[0].Track != "user" {
		t.Fatalf("track hits = %#v", hits)
	}
}

type memorySearchTransport func(*http.Request) (*http.Response, error)

func (f memorySearchTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := f(r)
	return fixtureResponseIdentity(r, response, err)
}

func TestDshbotSearchMemoryUnavailableNeverInventsHits(t *testing.T) {
	codes := []string{"method_not_found", "unimplemented"}
	for _, code := range codes {
		c := Client{BaseURL: "http://127.0.0.1", HTTPClient: &http.Client{Transport: memorySearchTransport(func(r *http.Request) (*http.Response, error) {
			var req clientRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			raw, _ := json.Marshal(map[string]any{"result": map[string]any{"ok": false, "error": map[string]any{"code": code, "message": "missing"}}})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
		})}}
		hits, err := c.DshbotSearchMemory(context.Background(), "b", "咖啡")
		if !errors.Is(err, ErrMemorySearchUnavailable) {
			t.Fatalf("%s mapped to %v", code, err)
		}
		if hits != nil {
			t.Fatalf("unavailable seam invented hits: %#v", hits)
		}
	}

	notFound := Client{BaseURL: "http://127.0.0.1", HTTPClient: &http.Client{Transport: memorySearchTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("missing"))}, nil
	})}}
	if hits, err := notFound.DshbotSearchMemory(context.Background(), "b", "咖啡"); !errors.Is(err, ErrMemorySearchUnavailable) || hits != nil {
		t.Fatalf("404 mapped to hits=%#v err=%v", hits, err)
	}
}

func TestDshbotSearchMemoryParsesWellFormedHostSuccess(t *testing.T) {
	calls := 0
	c := Client{BaseURL: "http://127.0.0.1", HTTPClient: &http.Client{Transport: memorySearchTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/dshbot/memory/search" {
			t.Fatalf("path %s", r.URL.Path)
		}
		var req clientRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		payload := req.Payload.(map[string]any)
		if req.Method != "memory/search" || payload["id"] != "b" || payload["query"] != "咖啡" || len(payload) != 2 {
			t.Fatalf("request %#v payload %#v", req, payload)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"ok":true,"value":{"hits":[{"track":"bot","text":"记得每天喝美式咖啡"}]}}}`))}, nil
	})}}
	hits, err := c.DshbotSearchMemory(context.Background(), "b", "咖啡")
	if err != nil || len(hits) != 1 || hits[0].Track != "bot" || hits[0].Text != "记得每天喝美式咖啡" || calls != 1 {
		t.Fatalf("hits=%#v err=%v calls=%d", hits, err, calls)
	}
}

func TestWhaleSearchMemoryContractAndMalformedSuccess(t *testing.T) {
	malformed := Client{BaseURL: "http://127.0.0.1", HTTPClient: &http.Client{Transport: memorySearchTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"ok":true,"value":{"hits":[{"track":"memory"}]}}`))}, nil
	})}}
	if hits, err := malformed.WhaleSearchMemory(context.Background(), "咖啡"); !errors.Is(err, ErrMemorySearchUnavailable) || hits != nil {
		t.Fatalf("malformed success accepted hits=%#v err=%v", hits, err)
	}

	c := Client{BaseURL: "http://127.0.0.1", HTTPClient: &http.Client{Transport: memorySearchTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/dsh-whale/memory/search" {
			t.Fatalf("path %s", r.URL.Path)
		}
		var req clientRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		payload := req.Payload.(map[string]any)
		if payload["query"] != "咖啡" || len(payload) != 1 {
			t.Fatalf("payload %#v", payload)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"result":{"ok":true,"value":{"hits":[]}}}`))}, nil
	})}}
	hits, err := c.WhaleSearchMemory(context.Background(), "咖啡")
	if err != nil || hits == nil || len(hits) != 0 {
		t.Fatalf("successful empty hits=%#v err=%v", hits, err)
	}
}
