package layoutstability

import "testing"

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
