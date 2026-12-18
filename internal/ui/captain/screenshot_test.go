package captain

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func writePNGShot(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// TestScreenshots renders the pane to PNGs for visual comparison against the
// approved prototype. It only writes when CAPTAIN_SHOT_DIR is set.
func TestScreenshots(t *testing.T) {
	dir := os.Getenv("CAPTAIN_SHOT_DIR")
	if dir == "" {
		t.Skip("CAPTAIN_SHOT_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dark := range []bool{false, true} {
		scheme := "light"
		if dark {
			scheme = "dark"
		}
		m, _ := fixtureModel()
		m.SystemDark = dark
		tt := newTester(&m, 380, 900)
		tt.SetDark(dark)
		tt.Frame()
		tt.Frame()
		writePNGShot(t, dir, "overview-"+scheme, tt)

		m2, st := fixtureModel()
		m2.SystemDark = dark
		for _, it := range m2.Snapshot.Items {
			if it.Status == StatusNeedsYou {
				st.OpenUID = it.UID
				m2.Snapshot.Detail = &Detail{Item: it, Events: []Event{
					{Kind: "made", Actor: "bot", Text: "创建了工作项", At: testNow - 24*60*60*1000},
					{Kind: "status", Actor: "bot", Text: "状态改为需要你拍板", At: testNow - 26*60*1000},
				}}
			}
		}
		tt2 := newTester(&m2, 380, 900)
		tt2.SetDark(dark)
		tt2.Frame()
		tt2.Frame()
		writePNGShot(t, dir, "detail-needsyou-"+scheme, tt2)

		// Execution detail with full evidence.
		m3, _ := fixtureExecDetailModel()
		m3.SystemDark = dark
		tt3 := newTester(&m3, 380, 900)
		tt3.SetDark(dark)
		tt3.Frame()
		tt3.Frame()
		writePNGShot(t, dir, "exec-detail-"+scheme, tt3)
	}
}
