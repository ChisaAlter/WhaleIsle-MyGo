package layoutstability

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLayoutStabilityScanner(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantHit bool
	}{
		{
			name: "bad-single-statement-loading",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, loading bool) {
	if loading {
		ui.Text(c, "Loading…")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-multi-statement-busy-block",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, busy bool) {
	disabled := false
	if busy {
		disabled = true
		ui.Text(c, "Saving…")
	}
	_ = disabled
}`,
			wantHit: true,
		},
		{
			name: "bad-multi-statement-busy-with-cancel-button",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, busy bool) {
	if busy {
		ui.Text(c, "Loading turn…")
		if ui.ButtonBase(c).Clicked() {
			return
		}
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-elseif-chain-without-unconditional-else",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, reloading, repo bool, status string) {
	if reloading {
		ui.Text(c, "Loading repository status…")
	} else if !repo {
		ui.Text(c, "Not a repo")
	} else if status != "" {
		ui.Text(c, status)
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-elseif-arm-loading-without-unconditional-else",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, errMsg string, loading bool) {
	if errMsg != "" {
		ui.Text(c, errMsg)
	} else if loading {
		ui.Text(c, "Loading…")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-pointer-guarded-branches-request",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, branchesRequest any) {
	if branchesRequest != nil {
		ui.Text(c, "Loading branches…")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-pointer-guarded-comparison-with-cancel",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, comparison any) {
	if comparison != nil {
		ui.Text(c, "Comparing…")
		if ui.ButtonBase(c).Clicked() {
			_ = comparison
		}
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-pointer-guarded-generation-elseif",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, generation any) {
	if generation != nil {
		ui.Text(c, "Generating; keep editing.")
		if ui.ButtonBase(c).Clicked() {
			_ = generation
		}
	} else if ui.ButtonBase(c).Clicked() {
		_ = generation
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-pointer-guarded-task-collapsing-form-else",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, task any, prMode bool) {
	if task != nil {
		ui.Text(c, "Preparing next action…")
	} else {
		if prMode {
			ui.ButtonBase(c)
		}
	}
}`,
			wantHit: true,
		},
		{
			name: "good-fixed-height-status-seat",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, busy bool) {
	ui.Row(c).FillWidth().Height(18).Children(func() {
		if busy {
			ui.Text(c, "Saving…")
		}
	})
}`,
			wantHit: false,
		},
		{
			name: "good-fixed-size-container",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, loading bool) {
	ui.Box(c).Size(120, 20).Children(func() {
		if loading {
			ui.Text(c, "Loading…")
		}
	})
}`,
			wantHit: false,
		},
		{
			name: "good-absolute-overlay-text",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, loading bool) {
	if loading {
		ui.Text(c, "Loading…").Absolute()
	}
}`,
			wantHit: false,
		},
		{
			name: "good-attach-overlay-text",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, loading bool) {
	if loading {
		ui.Text(c, "Loading…").Attach()
	}
}`,
			wantHit: false,
		},
		{
			name: "good-overlay-wrapper-function",
			src: `package p
import "github.com/egoist/mygo/ui"
func paintDialog(c *ui.Context, loading bool) {
	if loading {
		ui.Text(c, "Loading…")
	}
}`,
			wantHit: false,
		},
		{
			name: "good-early-return-replacement",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, loading bool) {
	if loading {
		ui.Text(c, "Loading…")
		return
	}
	ui.Text(c, "Ready")
}`,
			wantHit: false,
		},
		{
			name: "good-matching-unconditional-else-placeholder",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, loading bool) {
	if loading {
		ui.Text(c, "Loading…")
	} else {
		ui.Text(c, "Idle")
	}
}`,
			wantHit: false,
		},
		{
			name: "bad-row-wrapped-state-dot",
			src: `package p
import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/widgets"
)
func f(c *ui.Context, loading bool) {
	if loading {
		ui.Row(c).FillWidth().Children(func() {
			widgets.StateDot(c, widgets.StateRunning)
		})
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-box-wrapped-spinner",
			src: `package p
import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
)
func f(c *ui.Context, loading bool) {
	if loading {
		ui.Box(c).FillWidth().Children(func() {
			coss.Spinner(c, coss.SpinnerOptions{})
		})
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-fixed-height-panel-with-sibling-flow",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, loading bool) {
	ui.Column(c).Height(240).Children(func() {
		if loading {
			ui.Text(c, "Loading…")
		}
		ui.Text(c, "Body content")
	})
}`,
			wantHit: true,
		},
		{
			name: "bad-nested-container-inside-fixed-height-panel",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, loading bool) {
	ui.Box(c).Height(240).Children(func() {
		ui.Column(c).FillWidth().Children(func() {
			if loading {
				ui.Text(c, "Loading…")
			}
			ui.Text(c, "Body content")
		})
	})
}`,
			wantHit: true,
		},
		{
			name: "good-absolute-wrapped-spinner",
			src: `package p
import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
)
func f(c *ui.Context, loading bool) {
	if loading {
		ui.Box(c).Absolute().Children(func() {
			coss.Spinner(c, coss.SpinnerOptions{})
		})
	}
}`,
			wantHit: false,
		},
		{
			name: "good-single-slot-fixed-height-state-dot",
			src: `package p
import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/widgets"
)
func f(c *ui.Context, loading bool) {
	ui.Row(c).FillWidth().Height(20).Children(func() {
		if loading {
			widgets.StateDot(c, widgets.StateRunning)
		}
	})
}`,
			wantHit: false,
		},
		{
			name: "bad-aliased-ui-text",
			src: `package p
import myui "github.com/egoist/mygo/ui"
func f(c *myui.Context, loading bool) {
	if loading {
		myui.Text(c, "Loading…")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-dot-imported-ui-text",
			src: `package p
import . "github.com/egoist/mygo/ui"
func f(c *Context, loading bool) {
	if loading {
		Text(c, "Loading…")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-aliased-widgets-state-dot",
			src: `package p
import (
	myui "github.com/egoist/mygo/ui"
	w "whaleisle/internal/ui/widgets"
)
func f(c *myui.Context, loading bool) {
	if loading {
		myui.Row(c).FillWidth().Children(func() {
			w.StateDot(c, w.StateRunning)
		})
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-aliased-coss-spinner",
			src: `package p
import (
	myui "github.com/egoist/mygo/ui"
	cs "whaleisle/internal/ui/coss"
)
func f(c *myui.Context, loading bool) {
	if loading {
		myui.Box(c).FillWidth().Children(func() {
			cs.Spinner(c, cs.SpinnerOptions{})
		})
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-aliased-ui-sibling-flow-in-fixed-column",
			src: `package p
import myui "github.com/egoist/mygo/ui"
func f(c *myui.Context, loading bool) {
	myui.Column(c).Height(240).Children(func() {
		body := myui.Text(c, "Body")
		_ = body
		if loading {
			myui.Text(c, "Loading…")
		}
	})
}`,
			wantHit: true,
		},
		{
			name: "good-aliased-ui-trailing-fixed-row-status",
			src: `package p
import myui "github.com/egoist/mygo/ui"
func f(c *myui.Context, loading bool) {
	myui.Row(c).Height(24).Children(func() {
		myui.Text(c, "Title").Grow(1)
		if loading {
			myui.Text(c, "Loading…")
		}
	})
}`,
			wantHit: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hits, err := scanSource(tc.name+".go", tc.src)
			if err != nil {
				t.Fatalf("scanSource failed: %v", err)
			}
			gotHit := len(hits) > 0
			if gotHit != tc.wantHit {
				t.Fatalf("gotHit=%v wantHit=%v (hits=%v)", gotHit, tc.wantHit, hits)
			}
		})
	}
}

func TestScanRepoFailsOnSyntaxErrorAndCoversDesktopUI(t *testing.T) {
	t.Run("syntax error fails scanRepo", func(t *testing.T) {
		root := t.TempDir()
		p := filepath.Join(root, "internal", "ui", "broken", "view.go")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package broken\nfunc bad( {\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := scanRepo(root); err == nil {
			t.Fatal("expected scanRepo to fail on syntax error, got nil")
		}
	})

	t.Run("discovers desktop UI with aliased import", func(t *testing.T) {
		root := t.TempDir()
		p := filepath.Join(root, "internal", "desktop", "pet", "bad_view.go")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		src := `package pet
import myui "github.com/egoist/mygo/ui"
func render(c *myui.Context, loading bool) {
	if loading {
		myui.Text(c, "Loading…")
	}
}
`
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := scanRepo(root)
		if err != nil {
			t.Fatalf("scanRepo failed: %v", err)
		}
		if len(hits) != 1 {
			t.Fatalf("expected 1 violation from desktop UI file, got %v", hits)
		}
	})
}
