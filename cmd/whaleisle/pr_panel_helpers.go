package main

import (
	"strings"

	"whaleisle/internal/app/gitwork"
	desktopgit "whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/diffsurface"
	"whaleisle/internal/ui/i18n"
)

func prBranchFlow(info desktopgit.PRInfo) string {
	head := strings.TrimSpace(info.HeadRefName)
	base := strings.TrimSpace(info.BaseRefName)
	if head != "" && base != "" {
		return head + " → " + base
	}
	return head
}

func prCheckSummaryLabelAndTone(summary desktopgit.PRCheckSummary) (string, chrome.PRBadgeTone, diffsurface.PRReviewBadgeTone) {
	switch summary {
	case desktopgit.PRChecksPassing:
		return i18n.Pick("CI 通过", "CI pass"), chrome.PRBadgeSuccess, diffsurface.PRReviewBadgeSuccess
	case desktopgit.PRChecksFailing:
		return i18n.Pick("CI 失败", "CI fail"), chrome.PRBadgeError, diffsurface.PRReviewBadgeError
	case desktopgit.PRChecksPending:
		return i18n.Pick("CI 运行中", "CI pending"), chrome.PRBadgeWarning, diffsurface.PRReviewBadgeWarning
	default:
		return "", chrome.PRBadgeNeutral, diffsurface.PRReviewBadgeNeutral
	}
}

func prInfoBadges(info desktopgit.PRInfo) []chrome.PRBadge {
	var badges []chrome.PRBadge
	if info.IsDraft {
		badges = append(badges, chrome.PRBadge{Label: i18n.Pick("草稿", "Draft"), Tone: chrome.PRBadgeWarning})
	}
	if label, tone, _ := prCheckSummaryLabelAndTone(info.CheckSummary()); label != "" {
		badges = append(badges, chrome.PRBadge{Label: label, Tone: tone})
	}
	switch strings.ToUpper(strings.TrimSpace(info.ReviewDecision)) {
	case "APPROVED":
		badges = append(badges, chrome.PRBadge{Label: i18n.Pick("已批准", "Approved"), Tone: chrome.PRBadgeSuccess})
	case "CHANGES_REQUESTED":
		badges = append(badges, chrome.PRBadge{Label: i18n.Pick("需修改", "Changes requested"), Tone: chrome.PRBadgeError})
	case "REVIEW_REQUIRED":
		badges = append(badges, chrome.PRBadge{Label: i18n.Pick("待审阅", "Review required"), Tone: chrome.PRBadgeWarning})
	}
	switch strings.ToUpper(strings.TrimSpace(info.Mergeable)) {
	case "MERGEABLE":
		badges = append(badges, chrome.PRBadge{Label: i18n.Pick("可合并", "Mergeable"), Tone: chrome.PRBadgeSuccess})
	case "CONFLICTING":
		badges = append(badges, chrome.PRBadge{Label: i18n.Pick("有冲突", "Conflicting"), Tone: chrome.PRBadgeError})
	}
	return badges
}

func buildPRListItems(
	items []desktopgit.PRInfo,
	canAct bool,
	openReview func(number int),
	checkout func(number int),
) []chrome.PRListItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]chrome.PRListItem, 0, len(items))
	for _, item := range items {
		info := item
		n := info.Number
		row := chrome.PRListItem{
			Label:      desktopgit.FormatPRInfo(info),
			BranchFlow: prBranchFlow(info),
			Badges:     prInfoBadges(info),
		}
		if canAct && n > 0 {
			if openReview != nil {
				row.ReviewLabel = i18n.Pick("内联审查", "Inline review")
				row.OnReview = func() { openReview(n) }
			}
			if checkout != nil {
				row.CheckoutLabel = i18n.T(i18n.KeyGitPRCheckout)
				row.OnCheckout = func() { checkout(n) }
			}
		}
		out = append(out, row)
	}
	return out
}

func buildPRPanelGroups(
	rep desktopgit.PRReport,
	canAct bool,
	openReview func(number int),
	checkout func(number int),
) []chrome.PRPanelGroup {
	var groups []chrome.PRPanelGroup
	if items := buildPRListItems(rep.NeedsReview, canAct, openReview, checkout); len(items) > 0 {
		groups = append(groups, chrome.PRPanelGroup{
			Title: i18n.Pick("待我审阅", "Needs review"),
			Items: items,
		})
	}
	if items := buildPRListItems(rep.CreatedBy, canAct, openReview, checkout); len(items) > 0 {
		groups = append(groups, chrome.PRPanelGroup{
			Title: i18n.Pick("我创建的", "Created by me"),
			Items: items,
		})
	}
	if items := buildPRListItems(rep.Recent, canAct, openReview, checkout); len(items) > 0 {
		groups = append(groups, chrome.PRPanelGroup{
			Title: i18n.Pick("最近 PR", "Recent PRs"),
			Items: items,
		})
	}
	return groups
}

func prCheckItemTone(ch gitwork.PRReviewCheck) diffsurface.PRReviewBadgeTone {
	switch strings.ToLower(strings.TrimSpace(ch.Bucket)) {
	case "pass", "skipping":
		return diffsurface.PRReviewBadgeSuccess
	case "fail", "cancel":
		return diffsurface.PRReviewBadgeError
	case "pending":
		return diffsurface.PRReviewBadgeWarning
	}
	switch strings.ToUpper(strings.TrimSpace(ch.State)) {
	case "SUCCESS", "NEUTRAL", "SKIPPED":
		return diffsurface.PRReviewBadgeSuccess
	case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "FAIL":
		return diffsurface.PRReviewBadgeError
	case "PENDING", "IN_PROGRESS", "QUEUED", "WAITING", "REQUESTED":
		return diffsurface.PRReviewBadgeWarning
	default:
		return diffsurface.PRReviewBadgeNeutral
	}
}

func buildDiffPRReviewModel(
	snap gitwork.PRReviewSnapshot,
	gitCtl *gitwork.Controller,
	root string,
	gitCurrent func() bool,
) *diffsurface.PRReviewModel {
	if !snap.Active || snap.Number <= 0 {
		return nil
	}
	checkLabel, _, checkTone := prCheckSummaryLabelAndTone(snap.CheckSummary)
	checks := make([]diffsurface.PRReviewCheckItem, 0, len(snap.Checks))
	for _, ch := range snap.Checks {
		checks = append(checks, diffsurface.PRReviewCheckItem{
			Name:     ch.Name,
			State:    ch.State,
			Tone:     prCheckItemTone(ch),
			Workflow: ch.Workflow,
			Link:     ch.Link,
		})
	}
	number := snap.Number
	url := snap.URL
	host := snap.Host
	repo := snap.Repository
	return &diffsurface.PRReviewModel{
		Active:         true,
		Number:         number,
		Title:          snap.Title,
		Body:           snap.Body,
		State:          snap.State,
		IsDraft:        snap.IsDraft,
		ReviewDecision: snap.ReviewDecision,
		Mergeable:      snap.Mergeable,
		HeadRefName:    snap.HeadRefName,
		BaseRefName:    snap.BaseRefName,
		URL:            url,
		CheckSummary:   checkLabel,
		CheckTone:      checkTone,
		Checks:         checks,
		ChecksLoaded:   snap.ChecksLoaded,
		ChecksLoading:  snap.ChecksLoading,
		ChecksErr:      snap.ChecksErr,
		Patch:          snap.Patch,
		PatchTruncated: snap.PatchTruncated,
		DiffLoading:    snap.DiffLoading,
		DiffErr:        snap.DiffErr,
		ActionBusy:     snap.ActionBusy,
		ActionErr:      snap.ActionErr,
		OnBackToWorktree: func() {
			gitCtl.ClosePRReview()
		},
		OnRefresh: func() {
			if gitCurrent != nil && gitCurrent() {
				gitCtl.OpenPRReview(root, number)
			}
		},
		OnRefreshChecks: func() {
			if gitCurrent != nil && gitCurrent() {
				gitCtl.LoadPRChecks(root, number)
			}
		},
		OnMarkReady: func() {
			if gitCurrent != nil && gitCurrent() {
				gitCtl.MarkPRReady(root, number)
			}
		},
		OnEditSave: func(title, body string) {
			if gitCurrent != nil && gitCurrent() {
				gitCtl.EditPR(root, number, title, body)
			}
		},
		OnOpenExternal: func() {
			if gitCurrent != nil && gitCurrent() {
				if url != "" && repo != "" {
					gitCtl.OpenPRURL(root, url, host, repo)
				} else {
					gitCtl.PRView(root)
				}
			}
		},
		OnOpenCheckLink: func(link string) {
			if gitCurrent != nil && gitCurrent() {
				gitCtl.OpenPRCheckURL(root, link, host, repo)
			}
		},
	}
}
