package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseMiniSchema(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "mini-schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	inv, err := parseInventory(data)
	if err != nil {
		t.Fatalf("parseInventory: %v", err)
	}
	if inv.FormatVersion != 2 {
		t.Fatalf("formatVersion = %d", inv.FormatVersion)
	}
	if len(inv.Roots) != 3 {
		t.Fatalf("roots = %d, want 3", len(inv.Roots))
	}
	if inv.Roots[0].Kind != "header" || inv.Roots[0].Key != "SessionHeader" {
		t.Fatalf("root0 = %+v", inv.Roots[0])
	}
	if inv.Roots[1].Event != "turn/start" || inv.Roots[2].Event != "tool/call" {
		t.Fatalf("events = %q, %q", inv.Roots[1].Event, inv.Roots[2].Event)
	}
}

func TestParseRealPersistenceSchema(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "vendor", "deepseek-harness", "docs", "persistence-schema.json")
	data, err := os.ReadFile(path)
	if err != nil {
		path = filepath.Join("..", "..", "reference", "electron", "vendor", "deepseek-harness", "docs", "persistence-schema.json")
		data, err = os.ReadFile(path)
		if err != nil {
			t.Skipf("persistence-schema.json not available: %v", err)
		}
	}
	inv, err := parseInventory(data)
	if err != nil {
		t.Fatalf("parseInventory(%s): %v", path, err)
	}
	if inv.FormatVersion != 2 {
		t.Fatalf("formatVersion = %d", inv.FormatVersion)
	}
	if len(inv.Roots) < 50 {
		t.Fatalf("roots = %d, want >= 50", len(inv.Roots))
	}
	nEvent := 0
	for _, r := range inv.Roots {
		if r.Kind == "event" {
			nEvent++
		}
	}
	if nEvent < 40 {
		t.Fatalf("events = %d, want >= 40", nEvent)
	}
	t.Logf("parsed %s: %d roots, %d events", path, len(inv.Roots), nEvent)
}

func TestParsePooledNodesV2Schema(t *testing.T) {
	raw := []byte(`{
  "formatVersion": 2,
  "roots": [
    {"key":"SessionHeader","kind":"header","digest":"aaaaaaaaaaaaaaaa1111111111111111"},
    {"key":"event:team/mode","kind":"event","event":"team/mode","surface":false,"digest":"bbbbbbbbbbbbbbbb2222222222222222"}
  ],
  "types": [],
  "nodes": {
    "aaaaaaaaaaaaaaaa": {"kind":"object","properties":[{"name":"id","type":"cccccccccccccccc","optional":false}],"indices":[]},
    "bbbbbbbbbbbbbbbb": {"kind":"object","properties":[{"name":"enabled","type":"dddddddddddddddd","optional":false},{"name":"next","type":"bbbbbbbbbbbbbbbb","optional":true}],"indices":[]},
    "cccccccccccccccc": {"kind":"primitive","type":"string"},
    "dddddddddddddddd": {"kind":"primitive","type":"boolean"}
  }
}`)
	inv, err := parseInventory(raw)
	if err != nil {
		t.Fatalf("parseInventory pooled v2: %v", err)
	}
	if len(inv.Roots) != 2 {
		t.Fatalf("roots = %d, want 2", len(inv.Roots))
	}
	if len(inv.Roots[0].Schema.Nodes) != 2 || inv.Roots[0].Schema.Root != 0 {
		t.Fatalf("root0 schema = %+v", inv.Roots[0].Schema)
	}
	if len(inv.Roots[1].Schema.Nodes) != 2 || inv.Roots[1].Schema.Nodes[0].Properties[1].Type != 0 {
		t.Fatalf("root1 cyclic schema = %+v", inv.Roots[1].Schema)
	}
}

func TestParseRejectsBadVersion(t *testing.T) {
	_, err := parseInventory([]byte(`{"formatVersion":99,"roots":[{"key":"X","kind":"header","digest":"d","schema":{"root":0,"nodes":[{"kind":"primitive","type":"string"}]}}]}`))
	if err == nil {
		t.Fatal("expected error for formatVersion 99")
	}
}
