package captain

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/pagekit"
)

// Execution rendering: the 工作者 section of the overview and the execution
// detail view. Owner actions follow the design contract: primary merge with
// disabled reasons, danger discard behind an AlertDialog, stop only while
// active. 查看变更 expands the inline change evidence — the native git
// workbench is scoped to the workspace's own repository checkout and has no
// entry point for an arbitrary captain worktree plus base ref, so the diff
// surface here is the diffstat evidence itself.

func workStateLabel(state string) string {
	return tr("work.state." + state)
}

func workStateColor(t *design.Tokens, state string) ui.Color {
	switch state {
	case WorkSucceeded:
		return t.SuccessForeground
	case WorkFailed, WorkInterrupted:
		return t.Destructive
	case WorkRunning, WorkVerifying:
		return t.InfoForeground
	case WorkCanceled:
		return t.MutedForeground
	}
	return t.WarningForeground
}

func workStateBadge(c *ui.Context, state string, t *design.Tokens) {
	fg := workStateColor(t, state)
	ui.Box(c).Radius(design.RadiusSM).Background(fg.Alpha(0.1)).Padding(design.Sp(0.25), design.Sp(1.5)).Shrink(0).Children(func() {
		ui.Text(c, workStateLabel(state)).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(fg)
	})
}

// workersSection is the overview's 工作者 block: active executions with
// state and elapsed time, then the collapsed list of executions settled in
// the last 24 hours.
func workersSection(c *ui.Context, m Model, st *State, t *design.Tokens) {
	execs := m.Snapshot.Executions
	if len(execs) == 0 {
		return
	}
	var active, settled []Execution
	for _, x := range execs {
		if x.Active() {
			active = append(active, x)
		} else if x.SettledAt > 0 && m.Now-x.SettledAt < 24*60*60*1000 {
			settled = append(settled, x)
		}
	}
	if len(active) == 0 && len(settled) == 0 {
		return
	}
	ui.Column(c).FillWidth().Gap(design.Sp(1.5)).Children(func() {
		pagekit.Caption(c, tr("work.section")+" "+itoa(len(active)+len(settled)))
		for i := range active {
			executionRow(c, st, &active[i], m.Now, t)
		}
		if len(settled) > 0 {
			header := ui.ButtonBase(c).FillWidth().AlignItems(ui.Center).Gap(design.Sp(1.5)).Cursor(ui.CursorPointer).
				Padding(design.Sp(1), design.Sp(1)).Radius(design.RadiusMD).Label(tr("work.settled"))
			if header.Clicked() {
				st.WorkmenOpen = !st.WorkmenOpen
			}
			header.Children(func() {
				ic := coss.IconChevronDown
				if !st.WorkmenOpen {
					ic = coss.IconChevronRight
				}
				iconPaint(c, ic, design.IconXS, t.MutedForeground)
				pagekit.Caption(c, tr("work.settled")+" "+itoa(len(settled)))
			})
			if st.WorkmenOpen {
				for i := range settled {
					executionRow(c, st, &settled[i], m.Now, t)
				}
			}
		}
	})
}

// executionRow is the digest row of one execution.
func executionRow(c *ui.Context, st *State, x *Execution, now int64, t *design.Tokens) {
	row := ui.ButtonBase(c).FillWidth().AlignItems(ui.Center).Gap(design.Sp(2)).Cursor(ui.CursorPointer).
		Padding(design.Sp(2), design.Sp(2.5)).Radius(design.RadiusLG).Label(x.Title)
	row.Children(func() {
		iconPaint(c, coss.IconFile, design.IconSM, workStateColor(t, x.State))
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, x.Title).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).FontWeight(design.WeightMedium).TextColor(t.Foreground).NoWrap().Ellipsis("…")
			ui.Row(c).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				if x.ItemNumber > 0 {
					pagekit.Caption(c, "#"+itoa(x.ItemNumber))
				}
				if x.Active() {
					pagekit.Caption(c, relTime(now, x.CreatedAt))
				} else if x.SettledAt > 0 {
					pagekit.Caption(c, relTime(now, x.SettledAt))
				}
				if x.Merged {
					pagekit.Caption(c, tr("work.mergedTag"))
				}
				if x.Discarded {
					pagekit.Caption(c, tr("work.discardedTag"))
				}
			})
		})
		workStateBadge(c, x.State, t)
	})
	if row.Clicked() {
		st.OpenDispatch = x.DispatchID
		st.OpenUID = ""
	}
}

// executionDetailView paints the open execution: facts, verify evidence,
// summary/error, and the owner actions.
func executionDetailView(c *ui.Context, m Model, st *State, t *design.Tokens) {
	d := m.Snapshot.ExecDetail
	if d == nil {
		return
	}
	x := d.Execution
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(design.Sp(2), design.Sp(3), design.Sp(6), design.Sp(3)).Gap(design.Sp(3)).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(design.Sp(2)).Children(func() {
				if coss.Button(c, tr("detail.back"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Icon: coss.IconArrowLeft}).Clicked() {
					st.OpenDispatch = ""
					st.DiscardOpen = false
				}
				ui.Text(c, x.Title).FontSize(design.TextLG.Size).FixedLineHeight(design.TextLG.LineHeight).FontWeight(design.WeightSemibold).TextColor(t.Foreground).Grow(1).MinWidth(0)
				workStateBadge(c, x.State, t)
			})
			if d.ActionError != "" {
				errNote := d.ActionError
				if d.ActionCode == "work_changed" {
					errNote = errNote + " " + tr("work.changedRetry")
				}
				pagekit.Note(c, coss.AlertWarning, errNote, "", nil)
				if len(d.ConflictFiles) > 0 {
					ui.Column(c).FillWidth().Radius(design.RadiusLG).Border(design.BorderWidth, t.Border).Padding(design.Sp(2)).Gap(design.Sp(1)).Children(func() {
						pagekit.Caption(c, tr("work.conflictFiles"))
						for _, f := range d.ConflictFiles {
							pagekit.Body(c, f)
						}
					})
				}
			}
			if d.MergeNote != "" {
				pagekit.Note(c, coss.AlertInfo, d.MergeNote, "", nil)
			}

			ui.Row(c).FillWidth().Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				if x.ItemNumber > 0 {
					if coss.Button(c, tr("work.linkedItem", "{n}", itoa(x.ItemNumber)), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
						st.OpenUID = x.ItemUID
						st.OpenDispatch = ""
						st.DiscardOpen = false
					}
				}
				if x.WorkerSessionID != "" && m.OnOpenSession != nil {
					if coss.Button(c, tr("work.openSession"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
						m.OnOpenSession(x.WorkerSessionID)
					}
				}
			})

			if x.State == WorkParked {
				when := ""
				if x.ParkedDeadline > 0 {
					when = clockTime(x.ParkedDeadline)
				}
				pagekit.Note(c, coss.AlertWarning, tr("work.parkedNote", "{reason}", x.ParkedReason, "{time}", when), "", nil)
			}

			executionActions(c, m, st, d, t)

			if !st.DiffClosed {
				changesSection(c, d, x, t)
			}

			if x.VerifyCommand != "" {
				ui.Column(c).FillWidth().Gap(design.Sp(1)).Children(func() {
					pagekit.Caption(c, tr("work.verify"))
					ui.Row(c).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
						pagekit.Body(c, x.VerifyCommand)
						if x.VerifyStatus != "" {
							pagekit.Caption(c, tr("work.verifyStatus."+x.VerifyStatus))
						}
					})
					if x.VerifyTail != "" {
						ui.Box(c).FillWidth().Radius(design.RadiusMD).Background(t.Muted).Padding(design.Sp(2)).Children(func() {
							ui.Text(c, x.VerifyTail).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(t.MutedForeground)
						})
					}
				})
			}
			if x.Summary != "" {
				ui.Column(c).FillWidth().Gap(design.Sp(1)).Children(func() {
					pagekit.Caption(c, tr("work.summary"))
					pagekit.Body(c, x.Summary)
				})
			}
			if x.Error != "" {
				ui.Column(c).FillWidth().Gap(design.Sp(1)).Children(func() {
					pagekit.Caption(c, tr("work.error"))
					pagekit.Body(c, x.Error)
				})
			}
		})
	})
	if st.DiscardOpen {
		execDiscardDialog(c, m, st, &x)
	}
}

// changesSection is the inline change evidence behind 查看变更: worktree,
// branch, base, ahead and the diffstat.
func changesSection(c *ui.Context, d *ExecDetail, x Execution, t *design.Tokens) {
	factRows := [][2]string{}
	carrierLabel := tr("work.carrier.local")
	if x.Carrier == "ssh" {
		carrierLabel = tr("work.carrier.ssh", "{machine}", x.SSHMachine)
	}
	factRows = append(factRows, [2]string{tr("work.carrier"), carrierLabel})
	if x.PermissionPreset != "" {
		factRows = append(factRows, [2]string{tr("work.permissionPreset"), x.PermissionPreset})
	}
	if x.Carrier == "ssh" && x.RemoteWT != "" {
		factRows = append(factRows, [2]string{tr("work.remoteWorktree"), x.RemoteWT})
	}
	if x.WorktreePath != "" {
		factRows = append(factRows, [2]string{tr("work.worktree"), x.WorktreePath})
	}
	if x.Branch != "" {
		factRows = append(factRows, [2]string{tr("work.branch"), x.Branch})
	}
	if x.BaseRef != "" {
		factRows = append(factRows, [2]string{tr("work.baseRef"), x.BaseRef})
	}
	if x.Ahead > 0 {
		factRows = append(factRows, [2]string{tr("work.ahead"), itoa(x.Ahead)})
	}
	if x.DiffStat != "" {
		factRows = append(factRows, [2]string{tr("work.diffstat"), x.DiffStat})
	}
	if x.DiffStat == "" && x.Ahead == 0 {
		factRows = append(factRows, [2]string{tr("work.diffstat"), tr("work.noChanges")})
	}
	if len(factRows) == 0 {
		return
	}
	ui.Column(c).FillWidth().Radius(design.RadiusLG).Border(design.BorderWidth, t.Border).Padding(design.Sp(2), design.Sp(2.5)).Gap(design.Sp(1.5)).Children(func() {
		for _, row := range factRows {
			ui.Row(c).FillWidth().Gap(design.Sp(2)).Children(func() {
				ui.Box(c).Width(design.Sp(20)).Shrink(0).Children(func() {
					pagekit.Caption(c, row[0])
				})
				ui.Text(c, row[1]).FontSize(design.TextSM.Size).FixedLineHeight(design.TextSM.LineHeight).TextColor(t.Foreground).Grow(1).MinWidth(0)
			})
		}
		if d.Inspection.WorktreeDirty {
			pagekit.Caption(c, tr("work.worktreeDirty"))
		}
	})
}

// executionActions paints 查看变更 / 合并到 / 丢弃 / 停止 with their
// disabled-reason rules.
func executionActions(c *ui.Context, m Model, st *State, d *ExecDetail, t *design.Tokens) {
	x := d.Execution
	ui.Column(c).FillWidth().Gap(design.Sp(2)).Children(func() {
		mergeReason := ""
		switch {
		case x.State == WorkParked:
			mergeReason = tr("work.mergeBlocked.parked")
		case x.State != WorkSucceeded:
			mergeReason = tr("work.mergeBlocked.state")
		case x.Merged:
			mergeReason = tr("work.mergeBlocked.merged")
		case x.Discarded:
			mergeReason = tr("work.mergeBlocked.discarded")
		case d.Inspection.Loading:
			mergeReason = tr("work.mergeBlocked.loading")
		case d.Inspection.Error != "":
			mergeReason = tr("work.mergeBlocked.inspectError")
		case d.Inspection.AlreadyMerged:
			mergeReason = tr("work.mergeBlocked.already")
		case !d.Inspection.RepoClean:
			mergeReason = tr("work.mergeBlocked.dirty")
		}
		target := d.Inspection.TargetBranch
		if target == "" {
			target = "HEAD"
		}
		// One action row: the primary merge plus quiet actions, destructive
		// discard last as a danger outline; wraps only when the width requires.
		ui.Row(c).FillWidth().Wrap().Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
			if coss.Button(c, tr("work.viewChanges"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM}).Clicked() {
				st.DiffClosed = !st.DiffClosed
			}
			if coss.Button(c, tr("work.mergeInto", "{target}", target), coss.ButtonOptions{
				Variant: coss.ButtonDefault, Size: coss.ButtonSM,
				Disabled: m.WriteBusy || mergeReason != "", Loading: m.WriteBusy,
			}).Clicked() && m.OnWorkMerge != nil {
				m.OnWorkMerge(x.DispatchID, d.Inspection.TargetOid, d.Inspection.TreeOid)
			}
			if coss.Button(c, "", coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonIconSM, Icon: coss.IconRefresh, Label: tr("work.refresh")}).Clicked() && m.OnWorkRefresh != nil {
				m.OnWorkRefresh(x.DispatchID)
			}
			if x.Active() {
				if coss.Button(c, tr("work.stop"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonSM, Disabled: m.WriteBusy || x.State == WorkParked}).Clicked() && m.OnWorkStop != nil {
					m.OnWorkStop(x.DispatchID)
				}
			}
			if !x.Active() && !x.Discarded && !x.Merged {
				if coss.Button(c, tr("work.discard"), coss.ButtonOptions{Variant: coss.ButtonDestructiveOutline, Size: coss.ButtonSM, Disabled: m.WriteBusy}).Clicked() {
					st.DiscardOpen = true
				}
			}
		})
		if mergeReason != "" && x.State == WorkSucceeded {
			pagekit.Caption(c, mergeReason)
		}
		if x.State == WorkParked {
			pagekit.Caption(c, tr("work.stopBlocked.parked"))
		}
		if d.Inspection.Loading {
			pagekit.Caption(c, tr("work.inspecting"))
		}
		if !d.Inspection.Loading && d.Inspection.AlreadyMerged {
			pagekit.Caption(c, tr("work.alreadyMerged"))
		}
	})
}

// execDiscardDialog confirms the destructive discard.
func execDiscardDialog(c *ui.Context, m Model, st *State, x *Execution) {
	open := true
	coss.AlertDialog(c, &open, coss.DialogOptions{
		Title:       tr("work.discardTitle"),
		Description: tr("work.discardDescription"),
		MaxWidth:    440,
		Footer: func() {
			if coss.Button(c, tr("cancel.back"), coss.ButtonOptions{Variant: coss.ButtonOutline}).Clicked() {
				open = false
			}
			if coss.Button(c, tr("work.discardConfirm"), coss.ButtonOptions{
				Variant: coss.ButtonDestructive, Disabled: m.WriteBusy, Loading: m.WriteBusy,
			}).Clicked() && m.OnWorkDiscard != nil {
				m.OnWorkDiscard(x.DispatchID)
				open = false
			}
		},
	}, func() {
		pagekit.Body(c, tr("work.discardBody"))
	})
	if !open {
		st.DiscardOpen = false
	}
}
