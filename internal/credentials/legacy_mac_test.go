package credentials

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestLegacyMacSafeStorageSynthetic(t *testing.T) {
	// Independently generated with Python hashlib.pbkdf2_hmac + OpenSSL AES-CBC.
	// Neither the password nor JSON came from an account or a Keychain.
	blob, _ := hex.DecodeString("7631305b4e217df97c3793d529753da8a42be0f19c7913ee062272e72b8667f4f24b0a")
	before := bytes.Clone(blob)
	got, err := openLegacyMac(blob, []byte("synthetic-whale-fixture"))
	if err != nil || string(got) != `{"apiKey":"synthetic-only"}` {
		t.Fatalf("known-answer mismatch: %v", err)
	}
	if !bytes.Equal(blob, before) {
		t.Fatal("decoder mutated envelope")
	}
	if _, err := openLegacyMac(blob, []byte("wrong-fixture")); err == nil {
		t.Fatal("wrong password accepted")
	}
	for _, bad := range [][]byte{nil, []byte("plaintext"), blob[:3], blob[:len(blob)-1], append([]byte("v11"), blob[3:]...), append([]byte("v20"), blob[3:]...)} {
		if _, err := openLegacyMac(bad, []byte("synthetic-whale-fixture")); err == nil {
			t.Fatal("unknown/truncated format accepted")
		}
	}
	if _, err := openLegacyMac(blob, nil); err == nil {
		t.Fatal("missing password accepted")
	}
}

func TestMacSafeStorageEncoderMatchesIndependentCiphertext(t *testing.T) {
	// This independent known-answer vector is shared with the decoder fixture.
	want, _ := hex.DecodeString("7631305b4e217df97c3793d529753da8a42be0f19c7913ee062272e72b8667f4f24b0a")
	password := []byte("synthetic-whale-fixture")
	plain := []byte(`{"apiKey":"synthetic-only"}`)
	got, err := sealLegacyMac(plain, password)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("Electron CBC wire compatibility: %v", err)
	}
	if string(plain) != `{"apiKey":"synthetic-only"}` || string(password) != "synthetic-whale-fixture" {
		t.Fatal("encoder changed caller input")
	}
	for _, plain := range [][]byte{nil, []byte("1234567890123456"), []byte("中文 🔑 credential")} {
		ciphertext, err := sealLegacyMac(plain, password)
		if err != nil {
			t.Fatal(err)
		}
		roundTrip, err := openLegacyMac(ciphertext, password)
		if err != nil || !bytes.Equal(roundTrip, plain) {
			t.Fatalf("padding or UTF-8 changed: %v", err)
		}
	}
	if _, err := sealLegacyMac(plain, nil); err == nil {
		t.Fatal("encrypted without a password")
	}
}

func TestMacSafeStoragePasswordUsesExistingIdentityAndCreatesOnlyWhenAllowed(t *testing.T) {
	existing := []byte("original-application-password")
	adds := 0
	add := func([]byte) error { adds++; return nil }
	got, err := getMacSafeStoragePassword(true, func() ([]byte, error) { return bytes.Clone(existing), nil }, add)
	if err != nil || !bytes.Equal(got, existing) || adds != 0 {
		t.Fatal("existing shared identity was replaced")
	}
	clear(got)
	for _, denied := range []error{errKeychainNotFound, errors.New("authorization denied")} {
		for _, create := range []bool{false, true} {
			if create && errors.Is(denied, errKeychainNotFound) {
				continue
			}
			if _, err := getMacSafeStoragePassword(create, func() ([]byte, error) { return nil, denied }, add); !errors.Is(err, denied) || adds != 0 {
				t.Fatal("unreadable existing credentials created a replacement identity")
			}
		}
	}
	var added []byte
	got, err = getMacSafeStoragePassword(true, func() ([]byte, error) { return nil, errKeychainNotFound }, func(password []byte) error {
		added = bytes.Clone(password)
		return nil
	})
	random, decodeErr := base64.StdEncoding.DecodeString(string(added))
	if err != nil || decodeErr != nil || len(random) != 16 || !bytes.Equal(got, added) {
		t.Fatalf("new identity must use Chromium's 128-bit base64 password: %v", err)
	}
}

func TestMacSafeStoragePasswordCreationRaceReadsWinner(t *testing.T) {
	winner := []byte("existing-concurrent-electron-key")
	var loser []byte
	reads := 0
	got, err := getMacSafeStoragePassword(true, func() ([]byte, error) {
		reads++
		if reads == 1 {
			return nil, errKeychainNotFound
		}
		return bytes.Clone(winner), nil
	}, func(password []byte) error {
		loser = password
		return errKeychainDuplicate
	})
	if err != nil || !bytes.Equal(got, winner) || reads != 2 {
		t.Fatalf("duplicate creation did not retain the winning identity: %v", err)
	}
	if !bytes.Equal(loser, make([]byte, len(loser))) {
		t.Fatal("discarded password was not cleared")
	}
}

func TestMacSafeStorageIdentitySeparatesIsolatedFromOfficial(t *testing.T) {
	svcOff, acctOff, err := macSafeStorageIdentity(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("official identity: %v", err)
	}
	if svcOff != macSafeStorageService || acctOff != macSafeStorageAccount {
		t.Fatalf("unexpected official identity: %q / %q", svcOff, acctOff)
	}

	dirA := t.TempDir()
	rootA, err := os.OpenRoot(dirA)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rootA.Close() })

	dirB := t.TempDir()
	rootB, err := os.OpenRoot(dirB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rootB.Close() })

	svcA, acctA, err := macSafeStorageIdentity(dirA, rootA)
	if err != nil {
		t.Fatalf("isolated identity A: %v", err)
	}
	svcB, acctB, err := macSafeStorageIdentity(dirB, rootB)
	if err != nil {
		t.Fatalf("isolated identity B: %v", err)
	}
	if svcA == macSafeStorageService || !strings.HasPrefix(acctA, "isolated-") {
		t.Fatalf("isolated identity leaked official namespace: %q / %q", svcA, acctA)
	}
	if svcA != svcB || acctA == acctB {
		t.Fatalf("distinct isolated profiles did not derive distinct accounts: A=(%q,%q) B=(%q,%q)", svcA, acctA, svcB, acctB)
	}

	// Legacy official-key isolated envelope decrypts read-only via fallback and migrates to isolated key on save.
	legacyPwd := []byte("official-legacy-pass")
	payload, err := sealLegacyMac([]byte(`{"apiKey":"legacy-iso-key"}`), legacyPwd)
	if err != nil {
		t.Fatal(err)
	}
	keychainStore := map[string][]byte{
		macSafeStorageService + "\x00" + macSafeStorageAccount: legacyPwd,
	}
	readKC := func(svc, acct string) ([]byte, error) {
		v, ok := keychainStore[svc+"\x00"+acct]
		if !ok {
			return nil, errKeychainNotFound
		}
		return bytes.Clone(v), nil
	}
	addKC := func(svc, acct string, pw []byte) error {
		k := svc + "\x00" + acct
		if _, exists := keychainStore[k]; exists {
			return errKeychainDuplicate
		}
		keychainStore[k] = bytes.Clone(pw)
		return nil
	}

	plain, usedLegacy, err := openMacSafeStorageWithFallback(
		payload,
		func() ([]byte, error) { return readKC(svcA, acctA) },
		func() ([]byte, error) { return readKC(macSafeStorageService, macSafeStorageAccount) },
	)
	if err != nil || !usedLegacy || string(plain) != `{"apiKey":"legacy-iso-key"}` {
		t.Fatalf("legacy isolated fallback = (%q, usedLegacy=%v, err=%v)", string(plain), usedLegacy, err)
	}
	if _, exists := keychainStore[svcA+"\x00"+acctA]; exists {
		t.Fatal("read-only fallback must not create isolated Keychain entry")
	}

	// Save re-seals into the isolated identity when create=true (triggered by usedLegacy).
	isoPwd, err := getMacSafeStoragePassword(usedLegacy,
		func() ([]byte, error) { return readKC(svcA, acctA) },
		func(pw []byte) error { return addKC(svcA, acctA, pw) },
	)
	if err != nil {
		t.Fatalf("create isolated password during upgrade: %v", err)
	}
	migratedPayload, err := sealLegacyMac([]byte(`{"apiKey":"legacy-iso-key"}`), isoPwd)
	if err != nil {
		t.Fatal(err)
	}
	delete(keychainStore, macSafeStorageService+"\x00"+macSafeStorageAccount)

	migratedPlain, usedLegacyAfter, err := openMacSafeStorageWithFallback(
		migratedPayload,
		func() ([]byte, error) { return readKC(svcA, acctA) },
		func() ([]byte, error) { return readKC(macSafeStorageService, macSafeStorageAccount) },
	)
	if err != nil || usedLegacyAfter || string(migratedPlain) != `{"apiKey":"legacy-iso-key"}` {
		t.Fatalf("migrated isolated open = (%q, usedLegacy=%v, err=%v)", string(migratedPlain), usedLegacyAfter, err)
	}
}
