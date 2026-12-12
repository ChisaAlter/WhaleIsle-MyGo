package providerdiscovery

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type connectionFixtureTransport func(*http.Request) (*http.Response, error)

func (f connectionFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOfficialConnectionChecksOnlyExplicitHTTPSContract(t *testing.T) {
	target := EditorProbe{Namespace: "llm-pi-ai", Endpoint: "https://api.openai.com/v1", Protocol: "openai-responses", Key: "synthetic-fixture-key"}
	replyCode, calls := http.StatusOK, 0
	wire := connectionFixtureTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		time.Sleep(2 * time.Millisecond)
		if req.URL.String() != "https://api.openai.com/v1/models" || req.Method != http.MethodGet ||
			req.Header.Get("Authorization") != "Bearer synthetic-fixture-key" || req.Body != nil {
			t.Error("diagnostic departed the exact first-party read-only contract")
		}
		headers := make(http.Header)
		raw := `{"object":"list","data":[{"id":"synthetic-a"},{"id":"synthetic-b"}]}`
		if replyCode != http.StatusOK {
			headers.Set("Location", "https://elsewhere.invalid/model-list")
			raw = "only fixture content"
		}
		return &http.Response{StatusCode: replyCode, Header: headers, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	out := checkOfficialConnection(context.Background(), target, wire)
	if out.Outcome != ConnectionOK || out.Count != 2 || out.Elapsed <= 0 || calls != 1 {
		t.Fatalf("receipt did not come from the HTTPS transport: %+v; calls=%d", out, calls)
	}
	replyCode = http.StatusTemporaryRedirect
	out = checkOfficialConnection(context.Background(), target, wire)
	if out.Outcome != ConnectionUnavailable || calls != 2 {
		t.Fatalf("redirect did not terminate the diagnostic: %+v; calls=%d", out, calls)
	}
	target.Endpoint = "https://private-fixture.invalid/v1"
	out = checkOfficialConnection(context.Background(), target, wire)
	if out.Outcome != ConnectionUnsupported || calls != 2 {
		t.Fatal("an unsupported destination received a connection attempt")
	}
}
