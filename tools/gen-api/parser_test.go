package main

import (
	"os"
	"path/filepath"
	"testing"
)

func mustParse(t *testing.T, src string) *parsedFile {
	t.Helper()
	pf, err := parseTypertFile(src)
	if err != nil {
		t.Fatalf("parseTypertFile: %v", err)
	}
	return pf
}

func parseTestData(t *testing.T, pkg string) *parsedFile {
	t.Helper()
	path := filepath.Join("testdata", pkg, "lib", "typert.remote-client.js")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return mustParse(t, string(src))
}

func TestParseStrictObjectAndJson(t *testing.T) {
	src := `import { z } from 'zod'
const _req$schema = z.strictObject({ id: z.string(), payload: z.json().optional() })
const _res$schema = z.strictObject({ ok: z.boolean() })
export const TYPERT_REMOTE = createTypertRemoteInfo({
  package: '@test/strict-pkg',
  methods: {
    'demo/run': {
      parameters: [{ name: 'request', wire: 'request', source: 'json', codec: { schema: _req$schema, typeSymbol: '@test/strict-pkg#DemoRunRequest' } }],
      result: { mode: 'strict', codec: { schema: _res$schema, typeSymbol: '@test/strict-pkg#DemoRunResult' } },
    },
  },
}, z)
`
	pf := mustParse(t, src)
	if len(pf.file.Descriptors) != 1 {
		t.Fatalf("descriptors = %d, want 1", len(pf.file.Descriptors))
	}
	req := pf.schemas["_req$schema"]
	if req == nil || req.Kind != "object" || len(req.Fields) != 2 {
		t.Fatalf("req schema = %+v, want object with 2 fields", req)
	}
	if req.Fields[0].Name != "id" || req.Fields[0].Schema.Kind != "string" {
		t.Fatalf("field 0 = %+v", req.Fields[0])
	}
	if req.Fields[1].Name != "payload" || req.Fields[1].Schema.Kind != "unsupported" || !req.Fields[1].Schema.Optional {
		t.Fatalf("field 1 = %+v", req.Fields[1])
	}
	res := pf.schemas["_res$schema"]
	if res == nil || res.Kind != "object" || len(res.Fields) != 1 || res.Fields[0].Schema.Kind != "boolean" {
		t.Fatalf("res schema = %+v", res)
	}
}

func TestTokenizeSkipsCommentsStringsAndRegex(t *testing.T) {
	src := "// comment\n/* block */ const a = 'x' + \"/y\" + `tpl ${z}`;\nvar re = /ab[c]x/gi;"
	toks, err := tokenize(src)
	if err != nil {
		t.Fatalf("tokenize: %v", err)
	}
	var idents []string
	for _, tk := range toks {
		if tk.kind == tkIdent {
			idents = append(idents, tk.val)
		}
	}
	// The regex and string literals must not leak identifier tokens.
	want := []string{"const", "a", "var", "re"}
	if len(idents) != len(want) {
		t.Fatalf("idents = %v, want %v", idents, want)
	}
	for i := range want {
		if idents[i] != want[i] {
			t.Fatalf("idents = %v, want %v", idents, want)
		}
	}
}

func TestParseDshLLMFile(t *testing.T) {
	pf := parseTestData(t, "dsh-llm")
	if got := pf.file.Package; got != "@deepseek-ai/dsh-llm" {
		t.Fatalf("package = %q", got)
	}
	if len(pf.file.Descriptors) != 3 {
		t.Fatalf("descriptors = %d, want 3", len(pf.file.Descriptors))
	}
	e := pf.file.Descriptors[0]
	if e.FullName != "llm/discoverModels" || e.Stream || e.Kind != "direct" {
		t.Fatalf("unexpected first descriptor: %+v", e)
	}
	if len(e.Params) != 2 {
		t.Fatalf("params = %d, want 2", len(e.Params))
	}
	p0 := e.Params[0]
	if p0.Wire != "settingsNs" || p0.Source != "json" || p0.Lookup != "" {
		t.Fatalf("param 0 = %+v", p0)
	}
	if p0.TypeSymbol != "@deepseek-ai/dsh-llm#llm/discoverModels:settingsNs" {
		t.Fatalf("param 0 typeSymbol = %q", p0.TypeSymbol)
	}
	s0 := pf.schemas[p0.SchemaRef]
	if s0 == nil || s0.Kind != "string" {
		t.Fatalf("param 0 schema = %+v", s0)
	}
	p1 := e.Params[1]
	s1 := pf.schemas[p1.SchemaRef]
	if s1 == nil || s1.Kind != "object" || len(s1.Fields) != 4 {
		t.Fatalf("param 1 schema = %+v", s1)
	}
	if s1.Fields[0].Name != "provider" || s1.Fields[0].Schema.Kind != "string" || !s1.Fields[0].Schema.Optional {
		t.Fatalf("param 1 field 0 = %+v", s1.Fields[0])
	}
	res := pf.schemas[e.ResultSchemaRef]
	if res == nil || res.Kind != "array" || res.Elem == nil || res.Elem.Kind != "object" {
		t.Fatalf("result schema = %+v", res)
	}
	if e.ResultTypeSymbol != "@deepseek-ai/dsh-llm#llm/discoverModels:result" {
		t.Fatalf("result typeSymbol = %q", e.ResultTypeSymbol)
	}
}

func TestParseDshGoalFile(t *testing.T) {
	pf := parseTestData(t, "dsh-goal")
	if got := pf.file.Package; got != "@deepseek-ai/dsh-goal" {
		t.Fatalf("package = %q", got)
	}
	if len(pf.file.Descriptors) != 6 {
		t.Fatalf("descriptors = %d, want 6", len(pf.file.Descriptors))
	}
	var clear *endpointDesc
	for _, e := range pf.file.Descriptors {
		if e.FullName == "goals/clear" {
			clear = e
		}
	}
	if clear == nil {
		t.Fatalf("goals/clear not found")
	}
	if clear.ScopeContext != "agent" || clear.ScopeWire != "agentId" {
		t.Fatalf("scope = %q/%q", clear.ScopeContext, clear.ScopeWire)
	}
	if len(clear.Params) != 2 {
		t.Fatalf("params = %d, want 2", len(clear.Params))
	}
	p0 := clear.Params[0]
	if p0.Wire != "agentId" || p0.Source != "lookup" || p0.Lookup != "agent" {
		t.Fatalf("param 0 = %+v", p0)
	}
	if p0.TypeSymbol != "@deepseek-ai/dsh-session/types#SessionId" {
		t.Fatalf("param 0 typeSymbol = %q", p0.TypeSymbol)
	}
	// branded string schema: z.intersection(z.string(), z.unknown())
	s0 := pf.schemas[p0.SchemaRef]
	if s0 == nil || s0.Kind != "intersection" || len(s0.Members) != 2 {
		t.Fatalf("param 0 schema = %+v", s0)
	}
}

func TestParseStreamAndContextDescriptor(t *testing.T) {
	src := `/* Generated by @deepseek-ai/dsh-typert-generator from the Host FaceModel — do not edit. */
import { z } from 'zod'

const _p0$schema = z.string()
const _u$schema = z.number()

export const TYPERT_REMOTE = {
  package: '@test/stream-pkg',
  descriptors: [
    {
      id: '@test/stream-pkg#terminal/follow',
      service: 'terminal',
      namespace: 'terminal',
      method: 'follow',
      mode: 'stream',
      invocation: { kind: 'context', context: 'session', wire: 'sessionId' },
      cancellation: { parameter: 'signal' },
      uplink: {
        codec: {
          mode: 'strict',
          typeSymbol: '@test/types#UplinkItem',
          schema: _u$schema,
        },
      },
      parameters: [
        {
          name: 'id',
          wire: 'id',
          source: 'json',
          acceptsUndefined: true,
          codec: {
            mode: 'strict',
            typeSymbol: '@test/types#WebTerminalId',
            schema: _p0$schema,
          },
        },
      ],
      result: { mode: 'src-json' },
    },
  ],
}

export default TYPERT_REMOTE
`
	pf := mustParse(t, src)
	if len(pf.file.Descriptors) != 1 {
		t.Fatalf("descriptors = %d, want 1", len(pf.file.Descriptors))
	}
	e := pf.file.Descriptors[0]
	if !e.Stream || e.Kind != "context" || e.Context != "session" || e.ContextWire != "sessionId" {
		t.Fatalf("endpoint = %+v", e)
	}
	if e.Cancellation != "signal" || !e.HasUplink || e.UplinkTypeSymbol != "@test/types#UplinkItem" {
		t.Fatalf("endpoint = %+v", e)
	}
	if e.ResultMode != "src-json" || e.ResultSchemaRef != "" || e.ResultTypeSymbol != "" {
		t.Fatalf("result = mode %q ref %q symbol %q", e.ResultMode, e.ResultSchemaRef, e.ResultTypeSymbol)
	}
	if len(e.Params) != 1 || !e.Params[0].AcceptsUndefined {
		t.Fatalf("params = %+v", e.Params)
	}
	us := pf.schemas[e.UplinkSchemaRef]
	if us == nil || us.Kind != "number" {
		t.Fatalf("uplink schema = %+v", us)
	}
}

func TestParseLazyFactorySchemaAndCreateRef(t *testing.T) {
	// Current harness builds wrap each schema in a zero-arg factory with
	// nullish-coalescing cache assignment, and point codecs at `create`.
	src := `import { z } from 'zod'
let _p0$schema$value
const _p0$schema = () => (_p0$schema$value ??= z.intersection(z.string(), z.unknown()))
let _res$schema$value
const _res$schema = () => (_res$schema$value ??= z.object({
  'ok': z.boolean().readonly(),
}))

export const TYPERT_REMOTE = {
  package: '@test/lazy-pkg',
  descriptors: [
    {
      id: '@test/lazy-pkg#thing/ping',
      service: 'thing',
      namespace: 'thing',
      method: 'ping',
      invocation: { kind: 'direct' },
      parameters: [
        {
          name: 'id',
          wire: 'id',
          source: 'json',
          codec: {
            mode: 'strict',
            typeSymbol: '@test/types#Id',
            create: _p0$schema,
          },
        },
      ],
      result: {
        mode: 'strict',
        typeSymbol: '@test/lazy-pkg#thing/ping:result',
        create: _res$schema,
      },
    },
  ],
}
`
	pf := mustParse(t, src)
	if len(pf.file.Descriptors) != 1 {
		t.Fatalf("descriptors = %d, want 1", len(pf.file.Descriptors))
	}
	e := pf.file.Descriptors[0]
	if e.Params[0].SchemaRef != "_p0$schema" {
		t.Fatalf("param schema ref = %q", e.Params[0].SchemaRef)
	}
	s0 := pf.schemas["_p0$schema"]
	if s0 == nil || s0.Kind != "intersection" || len(s0.Members) != 2 {
		t.Fatalf("param schema = %+v", s0)
	}
	if e.ResultSchemaRef != "_res$schema" {
		t.Fatalf("result schema ref = %q", e.ResultSchemaRef)
	}
	res := pf.schemas["_res$schema"]
	if res == nil || res.Kind != "object" || len(res.Fields) != 1 || res.Fields[0].Name != "ok" {
		t.Fatalf("result schema = %+v", res)
	}
	if !res.Fields[0].Schema.Readonly {
		t.Fatalf("result field not readonly: %+v", res.Fields[0])
	}
}

func TestParseNestedAndRecursiveValueSchemas(t *testing.T) {
	// Exercises nested objects, records with recursive lazy references and
	// self-referential JsonValue-style unions.
	src := `import { z } from 'zod'
const JsonValue$schema = z.union([z.literal(null), z.string(), z.number(), z.array(z.lazy(() => JsonValue$schema)), z.record(z.string(), z.lazy(() => JsonValue$schema))])
const Outer$schema = z.object({
  'tree': z.record(z.string(), z.lazy(() => Outer$schema)),
  'value': JsonValue$schema,
})

export const TYPERT_REMOTE = {
  package: '@test/recursive',
  descriptors: [],
}
`
	pf := mustParse(t, src)
	outer := pf.schemas["Outer$schema"]
	if outer == nil || outer.Kind != "object" || len(outer.Fields) != 2 {
		t.Fatalf("outer schema = %+v", outer)
	}
	tree := outer.Fields[0]
	if tree.Name != "tree" || tree.Schema.Kind != "record" {
		t.Fatalf("tree field = %+v", tree)
	}
	jv := pf.schemas["JsonValue$schema"]
	if jv == nil || jv.Kind != "union" || len(jv.Members) != 5 {
		t.Fatalf("jsonvalue schema = %+v", jv)
	}
}

func TestParseLazyFactoryCallInsideZodLazy(t *testing.T) {
	src := `import { z } from 'zod'
let JsonValueRemoteCodec$schema$value
const JsonValueRemoteCodec$schema = () => (JsonValueRemoteCodec$schema$value ??= z.union([z.literal(null), z.string(), z.number(), z.literal(false), z.literal(true), z.array(z.lazy(() => JsonValueRemoteCodec$schema())), z.record(z.string(), z.lazy(() => JsonValueRemoteCodec$schema()))]))

export const TYPERT_REMOTE = {
  package: '@test/json-value',
  descriptors: [],
}
`
	pf := mustParse(t, src)
	jv := pf.schemas["JsonValueRemoteCodec$schema"]
	if jv == nil || jv.Kind != "union" || len(jv.Members) != 7 {
		t.Fatalf("jsonvalue schema = %+v", jv)
	}
	arr := jv.Members[5]
	if arr == nil || arr.Kind != "array" || arr.Elem == nil || arr.Elem.Kind != "lazy" || arr.Elem.Str != "JsonValueRemoteCodec$schema" {
		t.Fatalf("array lazy member = %+v", arr)
	}
}

func TestParseRemoteInfoMethodMap(t *testing.T) {
	src := `import { z } from 'zod'
import { createTypertRemoteInfo } from '@deepseek-ai/dsh-typert-protocol/remote-info'
let S$value
const S = () => (S$value ??= z.string())
export const TYPERT_REMOTE = createTypertRemoteInfo({
  package: '@test/current',
  methods: {
    'terminal/attach': {
      service: 'terminalController',
      mode: 'stream',
      invocation: { kind: 'direct' },
      scope: { context: 'agent', wire: 'agentId' },
      cancellation: { parameter: 'signal' },
      parameters: [
        { name: 'agent', wire: 'agentId', source: 'lookup', lookup: 'agent', codec: { mode: 'strict', typeSymbol: '@test#SessionId', create: S } },
        { name: 'id', source: 'json', acceptsUndefined: true, codec: { mode: 'strict', typeSymbol: '@test#Id', create: S } },
      ],
      uplink: { codec: { mode: 'strict', typeSymbol: '@test#Input', create: S } },
      result: { mode: 'strict', typeSymbol: '@test#Frame', create: S },
    },
    'other/read': {
      service: 'otherService',
      invocation: { kind: 'context', context: 'session', wire: 'sessionId' },
      parameters: [],
      result: { mode: 'src-json' },
    },
  },
}, z)
`
	pf := mustParse(t, src)
	if pf.file.Package != "@test/current" || len(pf.file.Descriptors) != 2 {
		t.Fatalf("file = %+v", pf.file)
	}
	e := pf.file.Descriptors[0]
	if e.ID != "@test/current#terminal/attach" || e.FullName != "terminal/attach" || e.Service != "terminalController" || !e.Stream || e.Kind != "direct" {
		t.Fatalf("descriptor = %+v", e)
	}
	if e.ScopeContext != "agent" || e.ScopeWire != "agentId" || e.Cancellation != "signal" || !e.HasUplink || e.UplinkSchemaRef != "S" || e.UplinkTypeSymbol != "@test#Input" {
		t.Fatalf("stream = %+v", e)
	}
	if len(e.Params) != 2 || e.Params[0].Wire != "agentId" || e.Params[0].Lookup != "agent" || e.Params[1].Wire != "id" || !e.Params[1].AcceptsUndefined || e.ResultSchemaRef != "S" {
		t.Fatalf("parameter/result = %+v", e)
	}
	other := pf.file.Descriptors[1]
	if other.Kind != "context" || other.Context != "session" || other.ContextWire != "sessionId" || other.ResultMode != "src-json" {
		t.Fatalf("context = %+v", other)
	}
}

func TestParseRemoteInfoRejectsMalformedMethodMap(t *testing.T) {
	for _, method := range []string{"terminal", "/attach", "terminal/", "terminal/a/b"} {
		src := "export const TYPERT_REMOTE = createTypertRemoteInfo({package:'@test/current',methods:{'" + method + "':{}}},z)"
		if _, err := parseTypertFile(src); err == nil {
			t.Fatalf("accepted malformed method %q", method)
		}
	}
}
