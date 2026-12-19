package chrome

import (
	"fmt"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

// PRBadgeTone maps semantic PR state to coss.Badge variants without importing
// desktop/app packages into chrome.
type PRBadgeTone uint8

const (
	PRBadgeNeutral PRBadgeTone = iota
	PRBadgeSuccess
	PRBadgeWarning
	PRBadgeError
	PRBadgeInfo
)

// PRBadge is a compact status badge displayed on a PR row or current-PR header.
type PRBadge struct {
	Label string
	Tone  PRBadgeTone
}

// PRListItem is one row in the title-bar PR panel.
type PRListItem struct {
	Label         string
	BranchFlow    string
	Badges        []PRBadge
	ReviewLabel   string
	OnReview      func()
	CheckoutLabel string
	OnCheckout    func()
	OpenLabel     string
	OnOpen        func()
}

// PRPanelGroup is a titled group of PR rows (e.g. Needs review, Created by me, Recent).
type PRPanelGroup struct {
	Title string
	Items []PRListItem
}

// PRPanel is a compact pull-request strip under the title bar.
type PRPanel struct {
	CurrentLabel  string
	CurrentBranch string
	CurrentBadges []PRBadge
	MissingGH     bool
	MissingGHText string
	EmptyText     string
	RefreshLabel  string
	RefreshBusy   bool
	ReviewLabel   string
	ReadyLabel    string
	ReadyBusy     bool
	ViewLabel     string
	CreateLabel   string
	CloseLabel    string
	Groups        []PRPanelGroup
	Recent        []PRListItem
	OnRefresh     func()
	OnReview      func()
	OnReady       func()
	OnView        func()
	OnCreate      func()
	OnClose       func()
}

func prBadgeVariant(tone PRBadgeTone) coss.BadgeVariant {
	switch tone {
	case PRBadgeSuccess:
		return coss.BadgeSuccess
	case PRBadgeWarning:
		return coss.BadgeWarning
	case PRBadgeError:
		return coss.BadgeError
	case PRBadgeInfo:
		return coss.BadgeInfo
	default:
		return coss.BadgeOutline
	}
}

func drawPRBadges(c *ui.Context, badges []PRBadge) {
	for i, b := range badges {
		if b.Label == "" {
			continue
		}
		coss.Badge(c, b.Label, coss.BadgeOptions{
			Variant: prBadgeVariant(b.Tone),
			Size:    coss.BadgeSM,
			Key:     i,
		})
	}
}

func drawPRListItem(c *ui.Context, key any, muted ui.Color, it PRListItem, fallbackIdx int) {
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Shrink(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
		label := it.Label
		if label == "" {
			label = fmt.Sprintf("#%d", fallbackIdx+1)
		}
		ui.Text(c, label).FontSize(theme.InterfaceSize(11)).TextColor(muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if it.BranchFlow != "" {
			ui.Text(c, it.BranchFlow).FontSize(theme.InterfaceSize(10)).TextColor(muted).Shrink(0).SingleLine()
		}
		drawPRBadges(c, it.Badges)
		if it.OnReview != nil && it.ReviewLabel != "" {
			if coss.Button(c, it.ReviewLabel, coss.ButtonOptions{Variant: coss.ButtonDefault, Size: coss.ButtonXS, Key: "pr-item-review"}).Shrink(0).Clicked() {
				it.OnReview()
			}
		}
		if it.OnCheckout != nil && it.CheckoutLabel != "" {
			if coss.Button(c, it.CheckoutLabel, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Key: "pr-checkout"}).Shrink(0).Clicked() {
				it.OnCheckout()
			}
		}
		if it.OnOpen != nil && it.OpenLabel != "" {
			if coss.Button(c, it.OpenLabel, coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Key: "pr-item-open"}).Shrink(0).Clicked() {
				it.OnOpen()
			}
		}
	})
}

// DrawPRPanel draws the PR overview strip when open is true.
func DrawPRPanel(c *ui.Context, colors TitleBarColors, open bool, m PRPanel) {
	if !open {
		return
	}
	muted := colors.Muted
	if muted.A == 0 && muted.R == 0 && muted.G == 0 && muted.B == 0 {
		muted = colors.Foreground
	}
	leftPad, rightPad := TitleBarSafeHorizontalPadding(c.TitleBar(), design.Sp(3))
	ui.Column(c.Key("git-pr-panel")).FillWidth().MinWidth(0).Shrink(0).Background(colors.Background).
		Padding(design.Sp(1.5), rightPad, design.Sp(1.5), leftPad).Gap(design.Sp(1)).
		Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Shrink(0).AlignItems(ui.Center).Gap(design.Sp(1.5)).Children(func() {
				summary := m.CurrentLabel
				if m.MissingGH && m.MissingGHText != "" {
					summary = m.MissingGHText
				} else if summary == "" && m.EmptyText != "" {
					summary = m.EmptyText
				}
				if summary != "" {
					ui.Text(c, summary).FontSize(theme.InterfaceSize(12)).TextColor(colors.Foreground).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				} else {
					ui.Box(c).Grow(1).MinWidth(0)
				}
				if !m.MissingGH {
					if m.CurrentBranch != "" {
						ui.Text(c, m.CurrentBranch).FontSize(theme.InterfaceSize(10)).TextColor(muted).Shrink(0).SingleLine()
					}
					drawPRBadges(c, m.CurrentBadges)
				}
				if !m.MissingGH && m.OnReview != nil && m.ReviewLabel != "" {
					if coss.Button(c, m.ReviewLabel, coss.ButtonOptions{Variant: coss.ButtonDefault, Size: coss.ButtonXS, Key: "pr-inline-review"}).Shrink(0).Clicked() {
						m.OnReview()
					}
				}
				if !m.MissingGH && m.OnReady != nil && m.ReadyLabel != "" {
					if coss.Button(c, m.ReadyLabel, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Loading: m.ReadyBusy, Key: "pr-ready"}).Shrink(0).Clicked() {
						m.OnReady()
					}
				}
				if !m.MissingGH && m.OnView != nil && m.ViewLabel != "" {
					if coss.Button(c, m.ViewLabel, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Key: "pr-view"}).Shrink(0).Clicked() {
						m.OnView()
					}
				}
				if !m.MissingGH && m.OnCreate != nil && m.CreateLabel != "" {
					if coss.Button(c, m.CreateLabel, coss.ButtonOptions{Variant: coss.ButtonDefault, Size: coss.ButtonXS, Key: "pr-create"}).Shrink(0).Clicked() {
						m.OnCreate()
					}
				}
				if m.OnRefresh != nil && m.RefreshLabel != "" {
					if coss.Button(c, m.RefreshLabel, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS, Loading: m.RefreshBusy, Key: "pr-refresh"}).Shrink(0).Clicked() {
						m.OnRefresh()
					}
				}
				if m.OnClose != nil && m.CloseLabel != "" {
					if coss.Button(c, m.CloseLabel, coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS, Key: "pr-close"}).Shrink(0).Clicked() {
						m.OnClose()
					}
				}
			})
			if !m.MissingGH {
				if len(m.Groups) > 0 {
					for gi, group := range m.Groups {
						if len(group.Items) == 0 {
							continue
						}
						g := group
						ui.Column(c.Key(fmt.Sprintf("pr-group-%d", gi))).FillWidth().MinWidth(0).Shrink(0).Gap(design.Sp(0.5)).Children(func() {
							if g.Title != "" {
								ui.Text(c, g.Title).FontSize(theme.InterfaceSize(10)).FontWeight(design.WeightMedium).TextColor(muted).SingleLine()
							}
							for i, item := range g.Items {
								drawPRListItem(c, i, muted, item, i)
							}
						})
					}
				} else {
					for i, item := range m.Recent {
						drawPRListItem(c, i, muted, item, i)
					}
				}
			}
		})
	border := colors.Border
	ui.Box(c).FillWidth().Height(1).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		design.DrawHairline(p, r, false, border)
	})
}
