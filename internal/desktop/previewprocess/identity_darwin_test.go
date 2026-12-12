//go:build darwin && (amd64 || arm64)

package previewprocess

import (
	"bytes"
	"strings"
	"testing"
)

func TestMacCodeField(t *testing.T) {
	validCDHash := strings.Repeat("a1B2", 10)
	sample := []byte(strings.Join([]string{
		"Executable=/Applications/WhaleIsle.app/Contents/MacOS/whaleisle",
		"Identifier=ai.deepseek.harness.gui.mygo",
		"OtherTeamIdentifier=IGNORED123",
		"TeamIdentifier=AB12CD34EF",
		"CDHash=" + validCDHash,
	}, "\n"))

	team, err := macCodeField(sample, "TeamIdentifier", `^[A-Z0-9]{10}$`)
	if err != nil {
		t.Fatalf("TeamIdentifier lookup failed: %v", err)
	}
	if team != "AB12CD34EF" {
		t.Fatalf("TeamIdentifier = %q, want AB12CD34EF", team)
	}

	hash, err := macCodeField(sample, "CDHash", `^[a-fA-F0-9]{40}$`)
	if err != nil {
		t.Fatalf("CDHash lookup failed: %v", err)
	}
	if hash != validCDHash {
		t.Fatalf("CDHash = %q, want %q", hash, validCDHash)
	}

	cases := []struct {
		name    string
		raw     string
		field   string
		pattern string
	}{
		{
			name:    "missing field",
			raw:     "Identifier=org.whaleisle.preview\n",
			field:   "TeamIdentifier",
			pattern: `^[A-Z0-9]{10}$`,
		},
		{
			name:    "duplicate field",
			raw:     "TeamIdentifier=AB12CD34EF\nTeamIdentifier=AB12CD34EF\n",
			field:   "TeamIdentifier",
			pattern: `^[A-Z0-9]{10}$`,
		},
		{
			name:    "pattern mismatch",
			raw:     "TeamIdentifier=notset\n",
			field:   "TeamIdentifier",
			pattern: `^[A-Z0-9]{10}$`,
		},
		{
			name:    "short cdhash",
			raw:     "CDHash=deadbeef\n",
			field:   "CDHash",
			pattern: `^[a-fA-F0-9]{40}$`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := macCodeField([]byte(tc.raw), tc.field, tc.pattern); err == nil {
				t.Fatalf("expected error, got %q", got)
			}
		})
	}
}

func TestMacSandboxEntitlements(t *testing.T) {
	valid := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>com.apple.security.app-sandbox</key>
	<true/>
</dict>
</plist>`)
	if err := macSandboxEntitlements(valid); err != nil {
		t.Fatalf("valid sandbox entitlements rejected: %v", err)
	}

	cases := []struct {
		name string
		raw  []byte
	}{
		{
			name: "empty",
			raw:  nil,
		},
		{
			name: "oversized",
			raw:  bytes.Repeat([]byte("a"), 65537),
		},
		{
			name: "malformed xml",
			raw:  []byte(`<plist version="1.0"><dict><key>com.apple.security.app-sandbox</key>`),
		},
		{
			name: "unexpected namespace",
			raw:  []byte(`<plist xmlns="http://example.com" version="1.0"><dict><key>com.apple.security.app-sandbox</key><true/></dict></plist>`),
		},
		{
			name: "unexpected plist version",
			raw:  []byte(`<plist version="2.0"><dict><key>com.apple.security.app-sandbox</key><true/></dict></plist>`),
		},
		{
			name: "unexpected dict attribute",
			raw:  []byte(`<plist version="1.0"><dict extra="1"><key>com.apple.security.app-sandbox</key><true/></dict></plist>`),
		},
		{
			name: "sandbox false",
			raw:  []byte(`<plist version="1.0"><dict><key>com.apple.security.app-sandbox</key><false/></dict></plist>`),
		},
		{
			name: "extra network entitlement",
			raw: []byte(`<plist version="1.0"><dict>
				<key>com.apple.security.app-sandbox</key><true/>
				<key>com.apple.security.network.client</key><true/>
			</dict></plist>`),
		},
		{
			name: "empty dict",
			raw:  []byte(`<plist version="1.0"><dict/></plist>`),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := macSandboxEntitlements(tc.raw); err == nil {
				t.Fatalf("expected error for %s entitlements", tc.name)
			}
		})
	}
}
