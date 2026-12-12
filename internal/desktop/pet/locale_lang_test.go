package pet

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"whaleisle/internal/config"
	"whaleisle/internal/processutil"
	ui18n "whaleisle/internal/ui/i18n"
)

func TestPetStaticHTMLDeclaresLangAndParts(t *testing.T) {
	raw, err := assets.ReadFile("assets/pet.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	if !strings.HasPrefix(html, `<!doctype html><html lang="zh-CN">`) {
		t.Fatalf("pet.html missing static root lang=\"zh-CN\": %q", html[:min(len(html), 80)])
	}
	for _, want := range []string{
		`<title lang="en">Whale Isle MyGo companion</title>`,
		`<canvas id="sprite" width="192" height="208" hidden lang="en" aria-label="Desktop pet"></canvas>`,
		`<div id="pet-body-hit" hidden role="button" tabindex="0" lang="en" aria-label="Desktop pet body"></div>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("pet.html missing H58 fixed-English lang attribute: %s", want)
		}
	}
}

func TestPetIndexHTMLPropagatesActiveLocale(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cfgLocale string
		wantLang  string
	}{
		{name: "chinese", cfgLocale: "zh", wantLang: `<html lang="zh-CN">`},
		{name: "english", cfgLocale: "en", wantLang: `<html lang="en">`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := config.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Update(func(c *config.Config) { c.Locale = tc.cfgLocale }); err != nil {
				t.Fatal(err)
			}
			p := &Companion{Store: store}
			rec := httptest.NewRecorder()
			p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "whale-pet://localhost/index.html", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			if !strings.HasPrefix(body, "<!doctype html>"+tc.wantLang) {
				t.Fatalf("served /index.html prefix = %q, want %q", body[:min(len(body), 80)], "<!doctype html>"+tc.wantLang)
			}
		})
	}
}

func TestRenderLangPageAllowlistAndFallback(t *testing.T) {
	orig := ui18n.Locale()
	t.Cleanup(func() { ui18n.SetLocale(orig) })

	page := []byte(`<!doctype html><html lang="zh-CN"><head></head></html>`)
	for _, tc := range []struct {
		name     string
		locale   string
		uiLocale string
		want     string
	}{
		{name: "zh-CN", locale: "zh-CN", uiLocale: "en", want: `<html lang="zh-CN">`},
		{name: "en-US", locale: "en-US", uiLocale: "zh-CN", want: `<html lang="en">`},
		{name: "empty-uses-storelocale-en", locale: "", uiLocale: "en", want: `<html lang="en">`},
		{name: "empty-uses-storelocale-zh", locale: "", uiLocale: "zh-CN", want: `<html lang="zh-CN">`},
		{name: "untrusted-injection-allowlisted", locale: `zh" onclick="alert(1)`, uiLocale: "zh-CN", want: `<html lang="en">`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ui18n.SetLocale(tc.uiLocale)
			got := string(renderLangPage(page, tc.locale))
			if !strings.HasPrefix(got, "<!doctype html>"+tc.want) {
				t.Fatalf("renderLangPage(%q) = %q, want prefix %q", tc.locale, got, "<!doctype html>"+tc.want)
			}
			if strings.Contains(got, "onclick=") {
				t.Fatalf("untrusted locale injected markup: %q", got)
			}
		})
	}
}

func TestPetStatusJSSyncsDocumentElementLang(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	script := `
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const nodes = new Map();
function makeNode(id) {
  return {
    id,
    hidden: false,
    textContent: '',
    title: '',
    className: '',
    dataset: {},
    attrs: {},
    style: { setProperty() {} },
    classList: { toggle() {} },
    addEventListener() {},
    setAttribute(k, v) { this.attrs[k] = String(v); },
    querySelectorAll() { return []; },
    contains() { return false; },
    focus() {},
    append() {},
    replaceChildren() {},
  };
}
const byId = id => {
  if (!nodes.has(id)) nodes.set(id, makeNode(id));
  return nodes.get(id);
};
const document = {
  documentElement: { lang: 'zh-CN', style: {} },
  activeElement: null,
  getElementById: byId,
  createElement: tag => makeNode('el-' + tag),
  addEventListener() {},
};
const window = { dispatchEvent() {} };
const context = vm.createContext({ window, document, Event: class { constructor(t) { this.type = t; } }, Intl, Number, Math, Date, String, setTimeout, clearTimeout });
vm.runInContext(fs.readFileSync('./assets/pet-status.js', 'utf8'), context);

window.WhalePetStatus.update({ State: 'idle', Presentation: { Locale: 'en' }, Care: {}, Growth: {}, Rest: { Sleeping: false } });
assert.equal(document.documentElement.lang, 'en');
window.WhalePetStatus.update({ State: 'idle', Presentation: { Locale: 'zh-CN' }, Care: {}, Growth: {}, Rest: { Sleeping: false } });
assert.equal(document.documentElement.lang, 'zh-CN');
window.WhalePetStatus.update({ State: 'idle', Presentation: { Locale: '' }, Care: {}, Growth: {}, Rest: { Sleeping: false } });
assert.equal(document.documentElement.lang, 'zh-CN');
`
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	processutil.Background(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pet-status.js lang sync failed: %v\n%s", err, out)
	}
}
