package providerdiscovery

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ConnectionOutcome string

const (
	ConnectionOK           ConnectionOutcome = "ok"
	ConnectionDenied       ConnectionOutcome = "denied"
	ConnectionUnavailable  ConnectionOutcome = "unavailable"
	ConnectionInvalidReply ConnectionOutcome = "invalid_reply"
	ConnectionUnsupported  ConnectionOutcome = "unsupported"
	ConnectionMissingKey   ConnectionOutcome = "missing_key"
	ConnectionCanceled     ConnectionOutcome = "canceled"
)

type ConnectionResult struct {
	Outcome ConnectionOutcome
	Elapsed time.Duration
	Count   int
}

type officialConnection struct {
	domain, endpoint, header string
	anthropicVersion         bool
}

// officialConnectionFor selects a fixed diagnostic URL by exact, explicit
// provider origin, API protocol and canonical path. No arbitrary gateway,
// regional endpoint, userinfo, escaped paths, port or query can receive a key.
func officialConnectionFor(target EditorProbe) (officialConnection, bool) {
	if target.Namespace != "llm-pi-ai" {
		return officialConnection{}, false
	}
	raw := strings.TrimSpace(target.Endpoint)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" ||
		u.Host != u.Hostname() || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return officialConnection{}, false
	}
	path := strings.TrimSuffix(u.Path, "/")
	openAI := target.Protocol == "openai-completions" || target.Protocol == "openai-responses"
	switch strings.ToLower(u.Host) {
	case "api.openai.com":
		if openAI && path == "/v1" {
			return officialConnection{"api.openai.com", "https://api.openai.com/v1/models", "Authorization", false}, true
		}
	case "api.anthropic.com":
		if target.Protocol == "anthropic-messages" && (path == "" || path == "/v1") {
			return officialConnection{"api.anthropic.com", "https://api.anthropic.com/v1/models", "x-api-key", true}, true
		}
	case "api.deepseek.com":
		if target.Protocol == "anthropic-messages" && path == "/anthropic" {
			return officialConnection{"api.deepseek.com", "https://api.deepseek.com/models", "x-api-key", false}, true
		}
	}
	return officialConnection{}, false
}

// ConnectionDomain is the canonical name to show in the user's consent. The
// request is always built from this verified contract, never from the draft.
func ConnectionDomain(target EditorProbe) string {
	known, _ := officialConnectionFor(target)
	return known.domain
}

func ConnectionKeyReady(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 4096 {
		return false
	}
	for _, ch := range key {
		if ch < 33 || ch > 126 || ch == '*' {
			return false
		}
	}
	return true
}

func checkOfficialConnection(ctx context.Context, target EditorProbe, transport http.RoundTripper) ConnectionResult {
	known, ok := officialConnectionFor(target)
	if !ok {
		return ConnectionResult{Outcome: ConnectionUnsupported}
	}
	key := strings.TrimSpace(target.Key)
	if !ConnectionKeyReady(key) {
		return ConnectionResult{Outcome: ConnectionMissingKey}
	}
	if ctx.Err() != nil {
		return ConnectionResult{Outcome: ConnectionCanceled}
	}
	if transport == nil {
		// No environment/system proxy, shared clients, cookies or credentials.
		t := &http.Transport{
			Proxy: nil, DialContext: (&net.Dialer{Timeout: 7 * time.Second}).DialContext,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:    7 * time.Second,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 32 << 10,
		}
		defer t.CloseIdleConnections()
		transport = t
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, known.endpoint, nil)
	if err != nil {
		return ConnectionResult{Outcome: ConnectionUnsupported}
	}
	req.Header.Set("Accept", "application/json")
	if known.header == "Authorization" {
		key = "Bearer " + key
	}
	req.Header.Set(known.header, key)
	if known.anthropicVersion {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	start := time.Now()
	result := func(outcome ConnectionOutcome, count int) ConnectionResult {
		return ConnectionResult{Outcome: outcome, Elapsed: time.Since(start), Count: count}
	}
	reply, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return result(ConnectionCanceled, 0)
		}
		return result(ConnectionUnavailable, 0)
	}
	defer reply.Body.Close()
	switch reply.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return result(ConnectionDenied, 0)
	case http.StatusOK:
	default:
		return result(ConnectionUnavailable, 0)
	}
	const bodyLimit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(reply.Body, bodyLimit+1))
	if ctx.Err() != nil {
		return result(ConnectionCanceled, 0)
	}
	if err != nil || len(raw) > bodyLimit {
		return result(ConnectionInvalidReply, 0)
	}
	var listing struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &listing) != nil || listing.Data == nil {
		return result(ConnectionInvalidReply, 0)
	}
	ids := make(map[string]bool, len(listing.Data))
	for _, item := range listing.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			return result(ConnectionInvalidReply, 0)
		}
		ids[id] = true
	}
	return result(ConnectionOK, len(ids))
}

// CheckConnection takes no secret from the Host or credential store. It tests
// only the draft supplied by a deliberate click while this page owner is live.
func (c *Controller) CheckConnection(parent context.Context, target EditorProbe) ConnectionResult {
	c.mu.Lock()
	if !c.visible || c.call == nil || c.connectionCancel != nil {
		c.mu.Unlock()
		return ConnectionResult{Outcome: ConnectionCanceled}
	}
	c.connectionTicket++
	ticket := c.connectionTicket
	ctx, done := c.workContext(parent)
	c.connectionCancel = done
	c.mu.Unlock()
	defer done()
	out := checkOfficialConnection(ctx, target, nil)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.connectionTicket != ticket {
		return ConnectionResult{Outcome: ConnectionCanceled}
	}
	c.connectionCancel = nil
	if ctx.Err() != nil || !c.visible {
		return ConnectionResult{Outcome: ConnectionCanceled}
	}
	return out
}

func (c *Controller) cancelConnectionLocked() {
	if c.connectionCancel != nil {
		c.connectionTicket++
		c.connectionCancel()
		c.connectionCancel = nil
	}
}
