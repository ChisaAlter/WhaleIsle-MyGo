package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSignedNativeCatalogTransport(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader) // ephemeral unit-test identity only
	if err != nil {
		t.Fatal(err)
	}
	pin := base64.StdEncoding.EncodeToString(pub)
	body := []byte("{\"releases\":[]}\n")
	signed := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body))
	for _, tc := range []struct {
		name, body, sig, keys string
		status                int
		ok                    bool
	}{
		{"valid", string(body), signed, pin, http.StatusOK, true},
		{"unconfigured publisher", string(body), signed, "", http.StatusOK, false},
		{"bad key", string(body), signed, "invalid-key", http.StatusOK, false},
		{"empty signature", string(body), "", pin, http.StatusOK, false},
		{"missing signature", string(body), signed, pin, http.StatusNotFound, false},
		{"different bytes", string(body) + " ", signed, pin, http.StatusOK, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/catalog.json":
					w.Write([]byte(tc.body))
				case "/catalog.json.sig":
					w.WriteHeader(tc.status)
					w.Write([]byte(tc.sig))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			got, err := fetchSignedNativeCatalog(context.Background(), server.Client(), server.URL+"/catalog.json", tc.keys)
			if (err == nil) != tc.ok || (err == nil && string(got) != tc.body) {
				t.Fatalf("signed catalog: %q %v", got, err)
			}
		})
	}
}
