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

func TestFetchSignedJSONAndVerifyBytes(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pin := base64.StdEncoding.EncodeToString(pub)
	body := []byte(`{"id":"whalebridge","version":"1.2.3"}` + "\n")
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body))

	// Fail closed when no compiled-in keys are present.
	restoreEmpty := SetCatalogPublicKeysForTest("")
	t.Cleanup(restoreEmpty)
	if err := VerifySignedCatalogBytes(body, []byte(sig)); err == nil {
		t.Fatal("expected VerifySignedCatalogBytes to fail closed without keys")
	}

	// Valid key + valid signature succeeds.
	restorePin := SetCatalogPublicKeysForTest(pin)
	t.Cleanup(restorePin)
	if err := VerifySignedCatalogBytes(body, []byte(sig)); err != nil {
		t.Fatalf("VerifySignedCatalogBytes valid: %v", err)
	}
	if err := VerifySignedCatalogBytes(append([]byte(nil), body...), []byte("AAAA")); err == nil {
		t.Fatal("expected malformed signature to fail")
	}
	if err := VerifySignedCatalogBytes([]byte(`{"id":"whalebridge","version":"9.9.9"}`), []byte(sig)); err == nil {
		t.Fatal("expected tampered body to fail")
	}

	// SignatureURL appends .sig while preserving query strings.
	gotSigURL, err := SignatureURL("https://github.com/ChisaAlter/WhaleBridge/releases/latest/download/WhaleBridge-component.json?foo=1")
	if err != nil {
		t.Fatalf("SignatureURL: %v", err)
	}
	wantSigURL := "https://github.com/ChisaAlter/WhaleBridge/releases/latest/download/WhaleBridge-component.json.sig?foo=1"
	if gotSigURL != wantSigURL {
		t.Fatalf("SignatureURL = %q, want %q", gotSigURL, wantSigURL)
	}

	// FetchSignedJSON over loopback HTTP (used by component fixture tests).
	sigStatus := http.StatusOK
	sigPayload := sig
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_, _ = w.Write(body)
		case "/manifest.json.sig":
			w.WriteHeader(sigStatus)
			_, _ = w.Write([]byte(sigPayload))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got, err := FetchSignedJSON(context.Background(), srv.Client(), srv.URL+"/manifest.json")
	if err != nil || string(got) != string(body) {
		t.Fatalf("FetchSignedJSON valid: got=%q err=%v", got, err)
	}

	sigStatus = http.StatusNotFound
	if _, err := FetchSignedJSON(context.Background(), srv.Client(), srv.URL+"/manifest.json"); err == nil {
		t.Fatal("expected FetchSignedJSON to fail when .sig is missing")
	}

	sigStatus = http.StatusOK
	tampered := ed25519.Sign(priv, body)
	tampered[0] ^= 0xff
	sigPayload = base64.StdEncoding.EncodeToString(tampered)
	if _, err := FetchSignedJSON(context.Background(), srv.Client(), srv.URL+"/manifest.json"); err == nil {
		t.Fatal("expected FetchSignedJSON to fail when .sig is tampered")
	}
}
