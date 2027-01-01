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
			name: "bad-attach-named-inflow-function",
			src: `package p
import "github.com/egoist/mygo/ui"
func paintAttachmentRail(c *ui.Context, loading bool) {
	if loading {
		ui.Text(c, "Loading…")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-attach-named-closure-wrapper",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, busy bool, withAttachmentRead func(func())) {
	withAttachmentRead(func() {
		if busy {
			ui.Text(c, "Loading…")
		}
	})
}`,
			wantHit: true,
		},
		{
			name: "good-attachto-overlay-chain",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, anchor ui.Element, loading bool) {
	if loading {
		ui.Text(c, "Loading…").AttachTo(anchor)
	}
}`,
			wantHit: false,
		},
		{
			name: "bad-fetching-condition",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, fetching bool) {
	if fetching {
		ui.Text(c, "Fetching…")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-reading-condition",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, reading bool) {
	if reading {
		ui.Text(c, "Reading…")
	}
}`,
			wantHit: true,
		},
		{
			name: "good-negated-fetching-and-reading",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, fetching, reading bool) {
	if !fetching && !reading {
		ui.Text(c, "Ready")
	}
}`,
			wantHit: false,
		},
		{
			name: "bad-pending-nonempty-string",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, pending string) {
	if pending != "" {
		ui.Text(c, pending)
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-pending-activation-flag",
			src: `package p
import "github.com/egoist/mygo/ui"
type act struct{ Pending bool }
type access struct{ Activation act }
func f(c *ui.Context, a access) {
	if a.Activation.Pending {
		ui.Text(c, "Awaiting restart")
	}
}`,
			wantHit: true,
		},
		{
			name: "good-pending-negated-status-comparison",
			src: `package p
import "github.com/egoist/mygo/ui"
type item struct{ Status string }
func f(c *ui.Context, a item) {
	if a.Status != "pending" {
		ui.Text(c, a.Status)
	}
}`,
			wantHit: false,
		},
		{
			name: "good-pending-error-field",
			src: `package p
import "github.com/egoist/mygo/ui"
type review struct{ Error error }
func f(c *ui.Context, pending review) {
	if pending.Error != nil {
		ui.Text(c, pending.Error.Error())
	}
}`,
			wantHit: false,
		},
		{
			name: "good-pending-len-check",
			src: `package p
import "github.com/egoist/mygo/ui"
type member struct{ Pending []string }
func f(c *ui.Context, m member) {
	if len(m.Pending) > 0 {
		ui.Text(c, "Pending items")
	}
}`,
			wantHit: false,
		},
		{
			name: "good-pending-task-status-enum",
			src: `package p
import "github.com/egoist/mygo/ui"
type task struct{ Status string }
func f(c *ui.Context, t task) {
	if t.Status == "pending" {
		ui.Text(c, "Blocked")
	}
}`,
			wantHit: false,
		},
		{
			name: "good-pending-clear-confirm",
			src: `package p
import "github.com/egoist/mygo/ui"
type state struct{ ClearPending bool }
func f(c *ui.Context, s state) {
	if s.ClearPending {
		ui.Text(c, "Confirm clear")
	}
}`,
			wantHit: false,
		},
		{
			name: "good-pending-pointer-nil-check",
			src: `package p
import "github.com/egoist/mygo/ui"
type state struct{ Pending *string }
func f(c *ui.Context, s state) {
	if s.Pending != nil {
		ui.Text(c, *s.Pending)
	}
}`,
			wantHit: false,
		},
		{
			name: "bad-switch-tagless-loading-copy-without-default",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, errMsg string, loaded bool) {
	switch {
	case loaded:
		ui.Text(c, "Content")
	case errMsg == "":
		ui.Text(c, "正在读取预览…")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-switch-tagged-loading-cond-without-default",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, state string) {
	switch state {
	case "loading":
		ui.Text(c, "Please wait")
	case "ready":
		ui.Text(c, "Done")
	}
}`,
			wantHit: true,
		},
		{
			name: "bad-switch-spinner-without-default",
			src: `package p
import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
)
func f(c *ui.Context, errMsg string) {
	switch {
	case errMsg == "":
		coss.Spinner(c, coss.SpinnerOptions{})
	}
}`,
			wantHit: true,
		},
		{
			name: "good-switch-with-matching-default",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, errMsg string, loaded bool) {
	switch {
	case loaded:
		ui.Text(c, "Content")
	case errMsg == "":
		ui.Text(c, "正在读取预览…")
	default:
		ui.Text(c, "Unavailable")
	}
}`,
			wantHit: false,
		},
		{
			name: "good-switch-inside-fixed-height-slot",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, errMsg string) {
	ui.Row(c).FillWidth().Height(20).Children(func() {
		switch {
		case errMsg == "":
			ui.Text(c, "Loading preview…")
		}
	})
}`,
			wantHit: false,
		},
		{
			name: "good-switch-early-return-case",
			src: `package p
import "github.com/egoist/mygo/ui"
func f(c *ui.Context, errMsg string) {
	switch {
	case errMsg == "":
		ui.Text(c, "Loading preview…")
		return
	}
	ui.Text(c, "Ready")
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
