package i18n

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// carrierScan names a package and the fields, labels and text calls this shell
// paints. A line that matches both a carrier and a raw failure source shows a
// person the transport's own words, which is what internal/errcopy exists to
// prevent.
//
// The 5b surfaces are small and varied: several of them have no shared carrier
// to hang a local guard on, and ten copies of the same walk would be ten places
// to forget. One scan over all of them is the cheaper promise, and it fails for
// any of them that regrows a raw writer.
var carrierScan = []struct {
	dir     string
	carrier *regexp.Regexp
}{
	{"../remote", regexp.MustCompile(`\.Error = |ForwardError|CopyError|CreateError`)},
	{"../terminal", regexp.MustCompile(`renderError|selectionNotice|\.notice = |message = |ui\.Text\(c, shell\.`)},
	{"../diffsurface", regexp.MustCompile(`\.Status|ScanError|CompareError|GenerationError|RepositoryStatusError|errMsg|BranchStatus|SetDetails`)},
	{"../theme", regexp.MustCompile(`\.Status = `)},
	{"../frame", regexp.MustCompile(`NavigationError|closeError|JSONError|\.message = |fail\(`)},
	{"../projects", regexp.MustCompile(`NavigationError|Description:|ui\.Text\(c, `)},
	{"../im", regexp.MustCompile(`copyError|\.err = `)},
	{"../schedule", regexp.MustCompile(`\.status = `)},
	{"../assistant", regexp.MustCompile(`return err\.Error|ReviewText`)},
	{"../widgets/markdown", regexp.MustCompile(`label = `)},
	// The import wizard paints a session row's reason itself, so the launcher
	// owes every row a sentence rather than a string from below.
	{"../launcher", regexp.MustCompile(`label|ui\.Text\(c, |releaseText`)},
	// The importer is the row's model: it classifies a session it cannot copy
	// and hands over a category. Text put on an item here has no reader but
	// the screen, so it must not come from a failure.
	{"../../desktop/importer", regexp.MustCompile(`Label:|Group:|Reason:|Detail:|Message:`)},
	// boot is where a second classifier grew last time, and no CI job runs its
	// tests: the page's status line and its failure pane come from a failed
	// start, so this walk is the only thing watching them.
	{"../boot", regexp.MustCompile(`ui\.Text\(c, |StatusText = |Label\(`)},
	// The chat speaks a turn's failure and the sidebar speaks a Session's title,
	// and both take strings the Host wrote: the same walk keeps a new surface
	// from painting the transport's own text.
	{"../chat", regexp.MustCompile(`ui\.Text\(c, |ui\.Span\{Text:|Label\(`)},
	{"../sidebar", regexp.MustCompile(`ui\.Text\(c, |Label\(|Description\(`)},
	// The native Whale UI renderer paints program text and action failures:
	// failures go through errcopy (Alert, FieldError), never their own words.
	{"../openui", regexp.MustCompile(`paragraph\(|text\(|Alert\(|FieldError\(|Label\(`)},
	// hoststate is the copy every surface reads while the local service is not
	// ready: the sentence itself is the product, so nothing below it may leak a
	// failure's own words into it.
	{"../../hoststate", regexp.MustCompile(`Line:|Note:|Placeholder:|Action:|ui\.Text\(c, `)},
	// Audited UI packages whose painted status, alerts and labels must route
	// failures through internal/errcopy instead of painting raw error strings.
	{"../agents", regexp.MustCompile(`ui\.Text\(c, |Label\(|Description\(`)},
	{"../webview", regexp.MustCompile(`ui\.Text\(c, |Label\(`)},
	{"../browserpreview", regexp.MustCompile(`ui\.Text\(c, |ActionMessage\s*=|\.Error\s*=|Label\(`)},
	{"../market", regexp.MustCompile(`ui\.Text\(c, |Label\(`)},
	{"../pluginmanager", regexp.MustCompile(`ui\.Text\(c, |Label\(`)},
	{"../interaction", regexp.MustCompile(`ui\.Text\(c, |Label\(`)},
	{"../custompanel", regexp.MustCompile(`ui\.Text\(c, |Label\(`)},
	{"../settings", regexp.MustCompile(`ui\.Text\(c, |kText\(c, |kHint\(c, |kBody\(c, |kError\(c, |settingsNotice\(|settingsAuthoredFailure\(`)},
	{"../chrome", regexp.MustCompile(`ui\.Text\(c, |Label\(|Description\(|GenerateError|StatusText`)},
	{"../coss", regexp.MustCompile(`ui\.Text\(c, |Label\(|Description\(|FieldError\(|Alert\(|Error:`)},
	{"../dirpick", regexp.MustCompile(`ui\.Text\(c, |Label\(|CreateError|Message:|Alert\(`)},
	{"../filelink", regexp.MustCompile(`ui\.Text\(c, |Label\(`)},
	{"../pagekit", regexp.MustCompile(`ui\.Text\(c, |Label\(|FaultSentence\(|Note\(|Alert\(`)},
	{"../planpreview", regexp.MustCompile(`ui\.Text\(c, |Label\(|StatusMessage\(`)},
	{"../sessioncost", regexp.MustCompile(`ui\.Text\(c, |Label\(|FieldError\(|Alert\(|costText\(`)},
	{"../usage", regexp.MustCompile(`ui\.Text\(c, |Label\(|FaultSentence\(|Note\(|usageText\(`)},
	{"../welcome", regexp.MustCompile(`ui\.Text\(c, |Label\(|Hint|Note|welcomeNoticeCopy\(`)},
	{"../widgets", regexp.MustCompile(`ui\.Text\(c, |Label\(|Alert\(|AckLive\(|StatusLine\(`)},
	{"../widgets/ansi", regexp.MustCompile(`ui\.Text\(c, |Label\(`)},
	{"../widgets/diff", regexp.MustCompile(`ui\.Text\(c, |Label\(`)},
	{"../workspacepicker", regexp.MustCompile(`ui\.Text\(c, |Label\(|registrationFailureText|managementFailureText|ui\.Text`)},
}

// localCarrierGuardFiles lists UI packages that enforce raw-error prohibition
// in their own dedicated test files rather than carrierScan.
var localCarrierGuardFiles = map[string]string{
	"../chat":     "copy_test.go",
	"../composer": "copy_test.go",
	"../files":    "carrier_guard_test.go",
}

// carrierScanExemptions lists non-painting packages under internal/ui that
// intentionally do not carry painted user error copy.
var carrierScanExemptions = map[string]string{
	"../design":                 "design tokens only; renders no UI",
	"../design/gen":             "CLI code generator for design tokens",
	"../designguard":            "design literal AST guard package",
	"../i18n":                   "translation catalog and carrier guard package itself",
	"../settings/failurepolicy": "AST guard helper for settings failures",
	"../toastpolicy":            "AST guard helper prohibiting floating toasts",
}

// rawFailure is every field or call that carries a failure's own words. A
// painted line may match it only when the words never reach the screen: .Error()
// is the transport's, and the two import-catalog fields are the shape this scan
// was added for, where a scanner's message became a checkbox's second half.
var (
	rawFailure            = regexp.MustCompile(`\.Error\(\)|UnsupportedReason|UnsupportedDetail|\bllm-[a-z0-9._-]+\s*:`)
	commonPaintedCarriers = regexp.MustCompile(`pagekit\.(?:Title|SectionTitle|Strong|Body|Muted|Caption|Code|Danger|Note)\(|coss\.(?:Alert|FieldError)\(`)
)

// verbatimDiagnostics marks the one carrier whose job is to show the failure
// word for word: the progress panel that offers "copy full error". A person
// asking for the log text gets the log text there, and nowhere else.
const verbatimDiagnostics = "verbatim-diagnostics"

func scanRawCarrierViolations(dir, file string, source []byte, carrier *regexp.Regexp) []string {
	var hits []string
	for index, line := range strings.Split(string(source), "\n") {
		if !rawFailure.MatchString(line) || (!carrier.MatchString(line) && !commonPaintedCarriers.MatchString(line)) {
			continue
		}
		if strings.Contains(line, verbatimDiagnostics) {
			continue
		}
		hits = append(hits, file+":"+strconvLine(index+1)+" paints a raw error: "+strings.TrimSpace(line))
	}
	return hits
}

func strconvLine(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestPaintedCarriersNeverTakeARawError(t *testing.T) {
	scanned := 0
	for _, scan := range carrierScan {
		entries, err := os.ReadDir(scan.dir)
		if err != nil {
			t.Fatalf("read %s: %v", scan.dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			source, err := os.ReadFile(scan.dir + "/" + name)
			if err != nil {
				t.Fatalf("read %s/%s: %v", scan.dir, name, err)
			}
			scanned++
			for _, hit := range scanRawCarrierViolations(scan.dir, name, source, scan.carrier) {
				t.Errorf("%s/%s\n  use internal/errcopy.Sentence/Under (or *state.Fault) instead of raw error strings; add // %s only in explicit technical diagnostic panels",
					scan.dir, hit, verbatimDiagnostics)
			}
		}
	}
	if scanned == 0 {
		t.Fatal("scanned no source files")
	}
}

// TestAllUIPackagesCoveredByCarrierGuard enforces that every Go package under
// internal/ui with production source files is registered in carrierScan, has a
// local carrier guard test, or carries an explicit reason in carrierScanExemptions.
func TestAllUIPackagesCoveredByCarrierGuard(t *testing.T) {
	covered := make(map[string]bool, len(carrierScan)+len(localCarrierGuardFiles)+len(carrierScanExemptions))
	for _, scan := range carrierScan {
		covered[scan.dir] = true
	}
	for dir, guardFile := range localCarrierGuardFiles {
		if _, err := os.Stat(filepath.Join(dir, guardFile)); err != nil {
			t.Fatalf("local carrier guard %s/%s missing: %v", dir, guardFile, err)
		}
		covered[dir] = true
	}

	uiRoot := ".."
	prodDirs := map[string]bool{}
	err := filepath.WalkDir(uiRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(uiRoot, filepath.Dir(p))
		if err != nil {
			return err
		}
		prodDirs["../"+filepath.ToSlash(rel)] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var missing []string
	for dir := range prodDirs {
		if !covered[dir] && carrierScanExemptions[dir] == "" {
			missing = append(missing, dir)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("UI packages missing raw-error carrier guard coverage: %v\nRegister each painting package in internal/ui/i18n/carriers_test.go carrierScan (or explain why it renders no copy in carrierScanExemptions).", missing)
	}

	var stale []string
	for dir, reason := range carrierScanExemptions {
		if strings.TrimSpace(reason) == "" {
			stale = append(stale, dir+" (empty reason)")
		} else if !prodDirs[dir] {
			stale = append(stale, dir+" (no production .go files)")
		} else if covered[dir] {
			stale = append(stale, dir+" (already covered by carrierScan/local guard)")
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Fatalf("stale carrierScanExemptions entries: %v", stale)
	}
}

func TestCarrierScannerCatchesRawErrors(t *testing.T) {
	pat := regexp.MustCompile(`ui\.Text\(c, |Label\(`)
	bad := []byte("ui.Text(c, err.Error())\nLabel(\"fail: \" + err.Error())\npagekit.Muted(c, err.Error())\npagekit.Danger(c, err.Error())\ncoss.Alert(c, err.Error(), \"\", coss.AlertOptions{})\n")
	if hits := scanRawCarrierViolations("../demo", "demo.go", bad, pat); len(hits) != 5 {
		t.Fatalf("expected 5 carrier violations, got %v", hits)
	}
	ok := []byte("ui.Text(c, errcopy.Sentence(err))\npagekit.Muted(c, errcopy.Sentence(err))\nui.Text(c, err.Error()) // verbatim-diagnostics\n")
	if hits := scanRawCarrierViolations("../demo", "demo.go", ok, pat); len(hits) != 0 {
		t.Fatalf("unexpected carrier violations: %v", hits)
	}
}
