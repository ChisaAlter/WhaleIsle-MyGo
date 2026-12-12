package openui

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"whaleisle/internal/processutil"
)

func TestOpenUIViewerV1MatchesPinAndHasStaticLang(t *testing.T) {
	abs, err := filepath.Abs("viewer/viewer.html")
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadViewer(abs)
	if err != nil {
		t.Fatalf("LoadViewer(%s): %v", abs, err)
	}
	if !strings.HasPrefix(loaded, `<!doctype html><html lang="en">`) {
		t.Fatalf("viewer/viewer.html missing static lang=\"en\": %q", loaded[:min(len(loaded), 80)])
	}
}

func TestOpenUIShellV1PropagatesLocaleAndSyncsLang(t *testing.T) {
	id := Identity("host", "session", "message", 0)
	for _, tc := range []struct {
		locale   string
		wantLang string
		wantJSON string
	}{
		{locale: "", wantLang: "en", wantJSON: `"locale":"en"`},
		{locale: "en", wantLang: "en", wantJSON: `"locale":"en"`},
		{locale: "zh", wantLang: "zh-CN", wantJSON: `"locale":"zh"`},
	} {
		shell, err := Shell(`<!doctype html><html lang="en"><head></head><body></body></html>`, Render{
			InstanceID: id,
			Locale:     tc.locale,
			Program:    `root = Text("hello")`,
			State:      json.RawMessage(`{}`),
		}, 900, "light")
		if err != nil {
			t.Fatalf("Shell(locale=%q): %v", tc.locale, err)
		}
		if !strings.HasPrefix(shell, `<!doctype html><html lang="`+tc.wantLang+`">`) {
			t.Fatalf("outer shell missing lang=%q: %q", tc.wantLang, shell[:min(len(shell), 80)])
		}
		if !strings.Contains(shell, tc.wantJSON) {
			t.Fatalf("outer shell missing %s in initial render payload", tc.wantJSON)
		}
		if !strings.Contains(shell, `\u003chtml lang=\"`+tc.wantLang+`\"\u003e`) {
			t.Fatalf("child srcdoc missing injected html lang=%q", tc.wantLang)
		}
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	shell, err := Shell(`<!doctype html><html lang="en"><body></body></html>`, Render{
		InstanceID: id,
		Locale:     "en",
		Program:    "first",
		State:      json.RawMessage(`{}`),
	}, 900, "light")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Split(strings.Split(shell, "<script>")[1], "</script>")[0]
	fixture := `global.window=global;const listeners={};global.addEventListener=(n,f)=>listeners[n]=f;const sent=[];const fakeFrame={contentWindow:{postMessage:m=>sent.push(JSON.parse(JSON.stringify(m)))},setAttribute:()=>{}};global.document={documentElement:{lang:'en'},createElement:()=>fakeFrame,body:{append:()=>{}}};` + script + `
listeners.message({source:frame.contentWindow,origin:'null',data:{channel:'whale-openui',version:1,instanceId:instance,type:'ready'}});
if(sent.at(-1).locale!=='en')throw Error('initial locale missing');
window.__whaleOpenUIRender({instanceId:instance,program:'second',streaming:false,locale:'zh'});
if(sent.at(-1).locale!=='zh'||document.documentElement.lang!=='zh-CN')throw Error('live render locale update failed');
window.__previewTheme({appearance:'dark',variables:{'--whale-locale':'en'}});
if(sent.at(-1).locale!=='en'||document.documentElement.lang!=='en')throw Error('live theme locale update failed');
`
	cmd := exec.Command(node, "-e", fixture)
	processutil.Background(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("v1 shell locale sync: %v\n%s", err, out)
	}
}

func TestWhaleShellV2InjectsLangWithoutModifyingDiskAsset(t *testing.T) {
	viewer, err := LoadWhaleViewer()
	if err != nil {
		t.Fatal(err)
	}
	id := Identity("host", "session", "tool", 0)
	for _, tc := range []struct {
		locale   string
		wantLang string
	}{
		{locale: "", wantLang: "en"},
		{locale: "en", wantLang: "en"},
		{locale: "zh", wantLang: "zh-CN"},
	} {
		shell, err := Shell(viewer, Render{
			InstanceID: id,
			Revision:   1,
			Language:   "whale-ui",
			Locale:     tc.locale,
			Program:    `root = Text("hi")`,
			State:      json.RawMessage(`{}`),
		}, 900, "dark")
		if err != nil {
			t.Fatalf("whaleShell(locale=%q): %v", tc.locale, err)
		}
		if !strings.HasPrefix(shell, `<!doctype html><html lang="`+tc.wantLang+`">`) {
			t.Fatalf("whaleShell outer missing lang=%q: %q", tc.wantLang, shell[:min(len(shell), 80)])
		}
		if !strings.Contains(shell, `\u003chtml lang=\"`+tc.wantLang+`\"\u003e`) {
			t.Fatalf("whaleShell child srcdoc missing injected html lang=%q", tc.wantLang)
		}
	}
}

func TestInjectHTMLLangAllowlistsUntrustedInput(t *testing.T) {
	got := injectHTMLLang(`<!doctype html><html><head></head></html>`, `zh" onclick="alert(1)`)
	want := `<!doctype html><html lang="en"><head></head></html>`
	if got != want {
		t.Fatalf("injectHTMLLang = %q, want %q", got, want)
	}
}

func TestViewerV1IncludesHtmlViewLangAndSandbox(t *testing.T) {
	raw, err := os.ReadFile("viewer/viewer.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	if !strings.Contains(html, `<html lang="${`) {
		t.Fatal("viewer/viewer.html missing HtmlView <html lang= wrapper")
	}
	if !strings.Contains(html, `sandbox:"allow-scripts"`) {
		t.Fatal("viewer/viewer.html lost HtmlView sandbox=\"allow-scripts\"")
	}
}
