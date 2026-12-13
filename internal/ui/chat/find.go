package chat

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

const chatFindFlashDuration = 700 * time.Millisecond

// SearchHandoff carries cross-session search context (query and optional
// snippet) so the conversation view can open its find bar and locate the hit.
type SearchHandoff struct {
	Query   string
	Snippet string
}

// FindMatch describes one matched message in the currently loaded transcript.
type FindMatch struct {
	SourceMsgID      string
	SourceSeq        float64
	VisibleMsgID     string
	VisibleRowIndex  int
	FoldedControlKey string
	ThinkingMsgID    string
}

type findMemoKey struct {
	projKey       session.ProjectionKey
	messages      int
	firstID       string
	lastID        string
	binding       string
	selectedID    string
	mode          string
	query         string
	caseSensitive bool
	visibleCount  int
	projectedLen  int
	expandedLen   int
	expandedXOR   uint64
	expandedSum   uint64
}

// FindState owns the native inline find bar state, memoized match results, and
// row-level highlight reveal for one conversation pane.
type FindState struct {
	Open          bool
	Query         string
	CaseSensitive bool
	ActiveIndex   int

	focusPending       bool
	returnFocusPending bool
	jumpPending        bool
	lastEnterShift     bool
	pendingRevealMsgID string
	pendingRevealSeq   float64
	continueAfterLoad  bool
	loadBaselineCount  int
	pendingHandoff     *SearchHandoff
	sessionBinding     string
	sessionID          string
	memoReady          bool
	memoKey            findMemoKey
	matches            []FindMatch
	activeVisibleMsgID string
	flashMsgID         string
	flashStarted       time.Time
	rowRects           map[string]ui.Rect
	viewport           ui.Rect
	lastMessageCount   int
}

// TriggerOpen opens the inline find bar and focuses its search input.
func (f *FindState) TriggerOpen() {
	if f == nil {
		return
	}
	f.Open = true
	f.focusPending = true
	f.returnFocusPending = false
	if strings.TrimSpace(f.Query) != "" {
		f.jumpPending = true
	}
}

// Close hides the inline find bar, clears active match highlights, and requests
// focus return to the conversation transcript.
func (f *FindState) Close() {
	if f == nil {
		return
	}
	f.Open = false
	f.focusPending = false
	f.returnFocusPending = true
	f.jumpPending = false
	f.pendingRevealMsgID = ""
	f.pendingRevealSeq = 0
	f.continueAfterLoad = false
	f.pendingHandoff = nil
	f.activeVisibleMsgID = ""
	f.flashMsgID = ""
	f.flashStarted = time.Time{}
}

// ResetForSession clears transient find state when switching to a different session.
func (f *FindState) ResetForSession(binding, sessionID string) {
	if f == nil {
		return
	}
	if f.sessionBinding == binding && f.sessionID == sessionID {
		return
	}
	f.sessionBinding = binding
	f.sessionID = sessionID
	f.Open = false
	f.Query = ""
	f.ActiveIndex = 0
	f.focusPending = false
	f.returnFocusPending = false
	f.jumpPending = false
	f.pendingRevealMsgID = ""
	f.pendingRevealSeq = 0
	f.continueAfterLoad = false
	f.loadBaselineCount = 0
	f.memoReady = false
	f.matches = nil
	f.activeVisibleMsgID = ""
	f.flashMsgID = ""
	f.flashStarted = time.Time{}
	clear(f.rowRects)
}

// QueueHandoff schedules a snippet-first search handoff to execute on the next
// render of the target session.
func (f *FindState) QueueHandoff(binding, sessionID string, handoff SearchHandoff) {
	if f == nil {
		return
	}
	f.sessionBinding = binding
	f.sessionID = sessionID
	h := SearchHandoff{
		Query:   strings.TrimSpace(handoff.Query),
		Snippet: strings.TrimSpace(handoff.Snippet),
	}
	if h.Query == "" && h.Snippet == "" {
		return
	}
	f.pendingHandoff = &h
	f.Open = true
	f.focusPending = false
	f.continueAfterLoad = false
}

// Matches returns the currently memoized matches for inspection and tests.
func (f *FindState) Matches() []FindMatch {
	if f == nil {
		return nil
	}
	return f.matches
}

// ActiveVisibleMessageID returns the currently highlighted visible message ID.
func (f *FindState) ActiveVisibleMessageID() string {
	if f == nil {
		return ""
	}
	return f.activeVisibleMsgID
}

func cleanSearchSnippet(snippet string) string {
	s := strings.TrimSpace(snippet)
	s = strings.TrimPrefix(s, "...")
	s = strings.TrimPrefix(s, "…")
	s = strings.TrimSuffix(s, "...")
	s = strings.TrimSuffix(s, "…")
	return strings.TrimSpace(s)
}

func messageSearchableText(msg session.Message) string {
	var b strings.Builder
	writePart := func(s string) {
		if strings.TrimSpace(s) == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
	writePart(msg.Body)
	writePart(msg.Args)
	if len(msg.Files) > 0 {
		writePart(strings.Join(msg.Files, "\n"))
	}
	if msg.Command != nil {
		writePart(msg.Command.Name)
		writePart(msg.Command.Args)
		writePart(msg.Command.Text)
	}
	if msg.Tool != nil {
		appendToolSearchableText(&b, msg.Tool)
	}
	if msg.TurnDelivery != nil {
		for _, item := range msg.TurnDelivery.Files {
			writePart(item.Path)
			writePart(item.Description)
		}
	}
	if msg.Workflow != nil {
		writePart(msg.Workflow.Name)
	}
	if msg.Web != nil {
		writePart(msg.Web.Answer)
		writePart(msg.Web.URL)
	}
	return b.String()
}

func appendToolSearchableText(b *strings.Builder, tool *session.ToolCallView) {
	if tool == nil {
		return
	}
	write := func(s string) {
		if strings.TrimSpace(s) == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
	write(tool.Name)
	write(tool.Arguments)
	if tool.Call != nil {
		write(tool.Call.Body)
		write(tool.Call.Args)
	}
	if tool.Result != nil {
		write(tool.Result.Body)
	}
	for _, ev := range tool.Events {
		write(ev.Body)
	}
	for _, child := range tool.Children {
		appendToolSearchableText(b, child)
	}
}

func textMatchesQuery(text, query string, caseSensitive bool) bool {
	if query == "" || text == "" {
		return false
	}
	if caseSensitive {
		return strings.Contains(text, query)
	}
	return strings.Contains(strings.ToLower(text), strings.ToLower(query))
}

func buildFindMemoKey(m Model, visible, msgs []session.Message, query string, caseSensitive bool) findMemoKey {
	k := findMemoKey{
		projKey:       m.Snapshot.ProjectionKey(),
		messages:      len(m.Snapshot.Messages),
		binding:       m.Snapshot.PlanHistoryBinding,
		selectedID:    m.Snapshot.SelectedID,
		mode:          m.Preferences.TranscriptView,
		query:         query,
		caseSensitive: caseSensitive,
		visibleCount:  len(visible),
		projectedLen:  len(msgs),
	}
	if len(m.Snapshot.Messages) > 0 {
		k.firstID = m.Snapshot.Messages[0].ID
		k.lastID = m.Snapshot.Messages[len(m.Snapshot.Messages)-1].ID
	}
	if m.ThinkingExpanded != nil && len(*m.ThinkingExpanded) > 0 {
		k.expandedLen = len(*m.ThinkingExpanded)
		for key, val := range *m.ThinkingExpanded {
			h := hashFindString(key)
			if val {
				h ^= 0x9e3779b97f4a7c15
			}
			k.expandedXOR ^= h
			k.expandedSum += h
		}
	}
	return k
}

func hashFindString(s string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

// findTranscriptMatches matches query against all loaded visible messages and
// maps each hit onto its visible transcript row (or owning folded group).
func findTranscriptMatches(
	visible []session.Message,
	msgs []session.Message,
	controls map[string]transcriptControl,
	query string,
	caseSensitive bool,
) []FindMatch {
	q := strings.TrimSpace(query)
	if q == "" || len(visible) == 0 {
		return nil
	}
	visibleIndexByID := make(map[string]int, len(msgs))
	for i, msg := range msgs {
		if msg.ID != "" {
			if _, exists := visibleIndexByID[msg.ID]; !exists {
				visibleIndexByID[msg.ID] = i
			}
		}
	}
	type foldedOwner struct {
		rowIndex   int
		visibleID  string
		controlKey string
	}
	foldedByMember := make(map[string]foldedOwner)
	for i, msg := range msgs {
		ctrl, ok := controls[msg.ID]
		if !ok || ctrl.open {
			continue
		}
		for _, memberID := range ctrl.members {
			if memberID != "" {
				if _, exists := foldedByMember[memberID]; !exists {
					foldedByMember[memberID] = foldedOwner{
						rowIndex:   i,
						visibleID:  msg.ID,
						controlKey: ctrl.key,
					}
				}
			}
		}
	}
	var out []FindMatch
	seenFoldedGroup := make(map[string]bool)
	for _, src := range visible {
		if !textMatchesQuery(messageSearchableText(src), q, caseSensitive) {
			continue
		}
		if idx, ok := visibleIndexByID[src.ID]; ok {
			match := FindMatch{
				SourceMsgID:     src.ID,
				SourceSeq:       src.Seq,
				VisibleMsgID:    src.ID,
				VisibleRowIndex: idx,
			}
			if src.Kind == session.MessageKindThinking {
				match.ThinkingMsgID = src.ID
			}
			out = append(out, match)
			continue
		}
		if owner, ok := foldedByMember[src.ID]; ok {
			// Avoid duplicating the exact same source message; multiple folded
			// members in one group still allow expanding the group on first hit.
			dedupeKey := owner.visibleID + ":" + src.ID
			if seenFoldedGroup[dedupeKey] {
				continue
			}
			seenFoldedGroup[dedupeKey] = true
			match := FindMatch{
				SourceMsgID:      src.ID,
				SourceSeq:        src.Seq,
				VisibleMsgID:     owner.visibleID,
				VisibleRowIndex:  owner.rowIndex,
				FoldedControlKey: owner.controlKey,
			}
			if src.Kind == session.MessageKindThinking {
				match.ThinkingMsgID = src.ID
			}
			out = append(out, match)
		}
	}
	return out
}

func (f *FindState) ensureMatches(m Model, visible, msgs []session.Message, controls map[string]transcriptControl) []FindMatch {
	if !f.Open || strings.TrimSpace(f.Query) == "" {
		f.matches = nil
		f.memoReady = false
		f.ActiveIndex = 0
		f.activeVisibleMsgID = ""
		return nil
	}
	key := buildFindMemoKey(m, visible, msgs, f.Query, f.CaseSensitive)
	if f.memoReady && f.memoKey == key {
		return f.matches
	}
	f.memoKey = key
	f.memoReady = true
	f.matches = findTranscriptMatches(visible, msgs, controls, f.Query, f.CaseSensitive)
	if len(f.matches) == 0 {
		f.ActiveIndex = 0
		f.activeVisibleMsgID = ""
	} else {
		if f.ActiveIndex < 0 {
			f.ActiveIndex = 0
		}
		if f.ActiveIndex >= len(f.matches) {
			f.ActiveIndex = len(f.matches) - 1
		}
		f.activeVisibleMsgID = f.matches[f.ActiveIndex].VisibleMsgID
	}
	return f.matches
}

func (f *FindState) jumpToMatch(c *ui.Context, m Model, list *ui.ListState, idx int) {
	if len(f.matches) == 0 {
		f.activeVisibleMsgID = ""
		return
	}
	idx = ((idx % len(f.matches)) + len(f.matches)) % len(f.matches)
	f.ActiveIndex = idx
	match := f.matches[idx]
	f.activeVisibleMsgID = match.VisibleMsgID
	f.flashMsgID = match.VisibleMsgID
	f.flashStarted = c.Now()

	// If the match lives inside a folded group or collapsed thinking block,
	// expand it when ThinkingExpanded state is available and follow up on the
	// next frame to scroll directly to the revealed message row.
	expandedSomething := false
	if m.ThinkingExpanded != nil {
		if match.FoldedControlKey != "" && !workflowExpanded(m.ThinkingExpanded, match.FoldedControlKey, false) {
			if *m.ThinkingExpanded == nil {
				*m.ThinkingExpanded = map[string]bool{}
			}
			(*m.ThinkingExpanded)[match.FoldedControlKey] = true
			expandedSomething = true
		}
		if match.ThinkingMsgID != "" && !isThinkingExpanded(m.ThinkingExpanded, match.ThinkingMsgID) {
			if *m.ThinkingExpanded == nil {
				*m.ThinkingExpanded = map[string]bool{}
			}
			(*m.ThinkingExpanded)[match.ThinkingMsgID] = true
			expandedSomething = true
		}
	}
	if expandedSomething {
		f.pendingRevealMsgID = match.SourceMsgID
		f.pendingRevealSeq = match.SourceSeq
		f.memoReady = false
		c.Services().Invalidate()
	}
	if list != nil && match.VisibleRowIndex >= 0 {
		list.ScrollTo(transcriptMessageRow(m, match.VisibleRowIndex), ui.Center)
	}
}

func (f *FindState) applyPendingHandoff(c *ui.Context, m Model, visible, msgs []session.Message, controls map[string]transcriptControl, list *ui.ListState) {
	if f.pendingHandoff == nil {
		return
	}
	h := *f.pendingHandoff
	f.pendingHandoff = nil
	f.Open = true
	f.CaseSensitive = false
	f.ActiveIndex = 0
	f.memoReady = false

	snippet := cleanSearchSnippet(h.Snippet)
	query := strings.TrimSpace(h.Query)

	// Prefer snippet match to locate the exact message hit; if query also
	// matches that same message, keep query in the find bar so the user can
	// continue stepping across all matches of their search term.
	if snippet != "" {
		snippetMatches := findTranscriptMatches(visible, msgs, controls, snippet, false)
		if len(snippetMatches) > 0 {
			targetMsgID := snippetMatches[0].SourceMsgID
			if query != "" {
				queryMatches := findTranscriptMatches(visible, msgs, controls, query, false)
				for i, qm := range queryMatches {
					if qm.SourceMsgID == targetMsgID {
						f.Query = query
						f.matches = queryMatches
						f.memoKey = buildFindMemoKey(m, visible, msgs, f.Query, f.CaseSensitive)
						f.memoReady = true
						f.jumpToMatch(c, m, list, i)
						return
					}
				}
			}
			f.Query = snippet
			f.matches = snippetMatches
			f.memoKey = buildFindMemoKey(m, visible, msgs, f.Query, f.CaseSensitive)
			f.memoReady = true
			f.jumpToMatch(c, m, list, 0)
			return
		}
	}

	// Fallback to the original query (or cleaned snippet if query is empty).
	if query != "" {
		f.Query = query
	} else {
		f.Query = snippet
	}
	matches := f.ensureMatches(m, visible, msgs, controls)
	if len(matches) > 0 {
		f.jumpToMatch(c, m, list, 0)
	}
}

func (f *FindState) prepareFrame(c *ui.Context, m Model, visible, msgs []session.Message, controls map[string]transcriptControl, list *ui.ListState) {
	f.ResetForSession(m.Snapshot.PlanHistoryBinding, m.Snapshot.SelectedID)
	if f.pendingHandoff != nil {
		f.applyPendingHandoff(c, m, visible, msgs, controls, list)
		f.lastMessageCount = len(visible)
		return
	}
	if !f.Open {
		f.lastMessageCount = len(visible)
		return
	}
	matches := f.ensureMatches(m, visible, msgs, controls)

	// If a folded group was just expanded, land directly on the revealed source message.
	if f.pendingRevealMsgID != "" {
		targetID := f.pendingRevealMsgID
		targetSeq := f.pendingRevealSeq
		f.pendingRevealMsgID = ""
		f.pendingRevealSeq = 0
		for i, match := range matches {
			if match.SourceMsgID == targetID || (targetSeq > 0 && match.SourceSeq == targetSeq) {
				f.jumpToMatch(c, m, list, i)
				break
			}
		}
	}

	// Controlled single-page continuation after user clicked "Load earlier history".
	if f.continueAfterLoad && !m.Snapshot.HistoryPageBusy {
		if m.Snapshot.HistoryPageErr != nil || !m.Snapshot.HistoryHasMore || len(visible) != f.loadBaselineCount {
			f.continueAfterLoad = false
			if len(matches) > 0 {
				f.jumpToMatch(c, m, list, 0)
			}
		}
	}

	if f.jumpPending {
		f.jumpPending = false
		if len(matches) > 0 {
			f.jumpToMatch(c, m, list, f.ActiveIndex)
		}
	}
	f.lastMessageCount = len(visible)
}

func chatFindViewportActive(f *FindState, view ui.Element) {
	if f == nil || !f.Open {
		return
	}
	view.Draw(func(p *ui.Painter, box ui.Rect) {
		if f.rowRects == nil {
			f.rowRects = map[string]ui.Rect{}
		} else {
			clear(f.rowRects)
		}
		f.viewport = inspectorChatIntersect(box, p.ClipBounds())
	})
}

func chatFindRowGeometry(f *FindState, msg session.Message, root ui.Element, top, right, bottom, left float32) {
	if f == nil || !f.Open || msg.ID == "" {
		return
	}
	msgID := msg.ID
	root.DrawOver(func(p *ui.Painter, box ui.Rect) {
		if msgID != f.activeVisibleMsgID && msgID != f.flashMsgID {
			return
		}
		content := ui.Rect{
			X: box.X + left,
			Y: box.Y + top,
			W: max(float32(0), box.W-left-right),
			H: max(float32(0), box.H-top-bottom),
		}
		content = inspectorChatIntersect(content, p.ClipBounds())
		if content.W > 0 && content.H > 0 {
			if f.rowRects == nil {
				f.rowRects = map[string]ui.Rect{}
			}
			f.rowRects[msgID] = content
		}
	})
}

func chatFindHighlightOverlay(c *ui.Context, f *FindState) {
	if f == nil || !f.Open || (f.activeVisibleMsgID == "" && f.flashMsgID == "") {
		return
	}
	t := design.For(c)
	reduceMotion := c.Preferences().ReduceMotion
	ui.Overlay(c, func() {
		ui.Box(c.Key("chat-find-highlight")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().DrawOver(func(p *ui.Painter, _ ui.Rect) {
			targetID := f.activeVisibleMsgID
			if targetID == "" {
				targetID = f.flashMsgID
			}
			rect, ok := f.rowRects[targetID]
			if !ok || rect.W <= 0 || rect.H <= 0 {
				return
			}
			clipped := inspectorChatIntersect(rect, f.viewport)
			if clipped.W <= 0 || clipped.H <= 0 {
				return
			}
			fillAlpha := float32(0.10)
			strokeAlpha := float32(0.32)
			if !reduceMotion && f.flashMsgID == targetID && !f.flashStarted.IsZero() {
				if pulse := inspectorChatFlashOpacity(p.Now().Sub(f.flashStarted)); pulse > 0 {
					fillAlpha = max(fillAlpha, pulse*0.24)
					strokeAlpha = max(strokeAlpha, pulse*0.85)
					p.AnimationFrame()
				} else {
					f.flashStarted = time.Time{}
				}
			}
			padX := design.Sp(1)
			padY := design.Sp(0.5)
			box := ui.Rect{
				X: clipped.X - padX,
				Y: clipped.Y - padY,
				W: clipped.W + padX*2,
				H: clipped.H + padY*2,
			}
			p.Fill(box, t.Primary.Alpha(fillAlpha), design.RadiusXL)
			p.Stroke(box, t.Primary.Alpha(strokeAlpha), design.RadiusXL, 1)
		})
	})
}

func chatFindBarView(
	c *ui.Context,
	m Model,
	f *FindState,
	visible, msgs []session.Message,
	controls map[string]transcriptControl,
	list *ui.ListState,
	history *transcriptHistoryState,
) {
	if f == nil || !f.Open {
		return
	}
	c.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEnter {
			f.lastEnterShift = ev.Mods&ui.Shift != 0
		}
	})
	t := design.For(c)
	matches := f.matches
	if f.pendingRevealMsgID == "" {
		matches = f.ensureMatches(m, visible, msgs, controls)
	}
	queryTrimmed := strings.TrimSpace(f.Query)

	bar := ui.Row(c.Key("chat-find-bar")).FillWidth().Shrink(0).
		MinHeight(40).
		Padding(design.Sp(1.5), design.Sp(4), design.Sp(1.5), design.Sp(4)).
		Gap(design.Sp(2)).
		AlignItems(ui.Center).
		Justify(ui.SpaceBetween).
		Background(t.Card).
		DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 0.5, W: r.W, H: 0.5}, t.Border, 0)
		})

	bar.Children(func() {
		// Left cluster: search input, Aa case toggle, tabular counter, prev/next/close.
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).MaxWidth(540).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
			var input ui.Element
			ui.Box(c).Grow(1).Shrink(1).MinWidth(120).MaxWidth(320).Children(func() {
				input = coss.Input(c, &f.Query, coss.InputOptions{
					Key:         "chat-find-input",
					Size:        coss.InputSM,
					Label:       i18n.Pick("在对话中查找", "Find in conversation"),
					Placeholder: i18n.Pick("查找对话内容…", "Find in conversation…"),
				})
			})
			if f.focusPending {
				input.Focus()
				f.focusPending = false
			}
			if input.Changed() {
				f.memoReady = false
				f.ActiveIndex = 0
				f.continueAfterLoad = false
				matches = f.ensureMatches(m, visible, msgs, controls)
				if len(matches) > 0 {
					f.jumpToMatch(c, m, list, 0)
				} else {
					f.activeVisibleMsgID = ""
					f.flashMsgID = ""
				}
			}

			// Match-case "Aa" toggle button (fixed border width prevents layout shift).
			caseLabel := i18n.Pick("区分大小写", "Match case")
			caseBg := ui.Transparent
			caseBorder := t.Border
			caseFG := t.MutedForeground
			if f.CaseSensitive {
				caseBg = t.Primary.Mix(t.Background, 0.85)
				caseBorder = t.Primary.Alpha(0.4)
				caseFG = t.Primary
			}
			caseBtn := ui.ButtonBase(c.Key("chat-find-match-case")).
				Label(caseLabel).
				Tooltip(caseLabel).
				Shrink(0).
				Height(26).
				Padding(0, design.Sp(2), 0, design.Sp(2)).
				Radius(design.RadiusMD).
				BorderWidth(1).
				BorderColor(caseBorder).
				Background(caseBg).
				AlignItems(ui.Center).
				Justify(ui.Center).
				Cursor(ui.CursorPointer)
			caseBtn.Children(func() {
				ui.Text(c, "Aa").FontSize(theme.InterfaceSize(12)).FontWeight(design.WeightMedium).TextColor(caseFG).PassThrough()
			})
			if caseBtn.Clicked() {
				f.CaseSensitive = !f.CaseSensitive
				f.memoReady = false
				f.ActiveIndex = 0
				matches = f.ensureMatches(m, visible, msgs, controls)
				if len(matches) > 0 {
					f.jumpToMatch(c, m, list, 0)
				} else {
					f.activeVisibleMsgID = ""
					f.flashMsgID = ""
				}
			}

			// Tabular match counter.
			counter := "0/0"
			if len(matches) > 0 && f.ActiveIndex >= 0 && f.ActiveIndex < len(matches) {
				counter = fmt.Sprintf("%d/%d", f.ActiveIndex+1, len(matches))
			}
			ui.Text(c, counter).FontSize(theme.InterfaceSize(12)).TextColor(t.MutedForeground).Shrink(0)

			stepMatch := func(delta int) {
				if len(matches) == 0 {
					return
				}
				f.jumpToMatch(c, m, list, f.ActiveIndex+delta)
			}
			if !input.Composing() {
				if input.Shortcut(ui.Shift, ui.KeyEnter) {
					f.lastEnterShift = false
					stepMatch(-1)
				} else if input.Submitted() {
					shift := f.lastEnterShift
					f.lastEnterShift = false
					if shift {
						stepMatch(-1)
					} else {
						stepMatch(1)
					}
				}
			}

			prevLabel := i18n.Pick("上一个匹配项", "Previous match")
			nextLabel := i18n.Pick("下一个匹配项", "Next match")
			closeLabel := i18n.Pick("关闭查找", "Close find")

			if coss.Button(c, "", coss.ButtonOptions{
				Variant:  coss.ButtonGhost,
				Size:     coss.ButtonIconXS,
				Icon:     coss.IconChevronUp,
				Label:    prevLabel,
				Key:      "chat-find-prev",
				Disabled: len(matches) == 0,
			}).Tooltip(prevLabel).Clicked() {
				stepMatch(-1)
			}
			if coss.Button(c, "", coss.ButtonOptions{
				Variant:  coss.ButtonGhost,
				Size:     coss.ButtonIconXS,
				Icon:     coss.IconChevronDown,
				Label:    nextLabel,
				Key:      "chat-find-next",
				Disabled: len(matches) == 0,
			}).Tooltip(nextLabel).Clicked() {
				stepMatch(1)
			}
			closeClicked := coss.Button(c, "", coss.ButtonOptions{
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonIconXS,
				Icon:    coss.IconX,
				Label:   closeLabel,
				Key:     "chat-find-close",
			}).Tooltip(closeLabel).Clicked()
			escapePressed := !input.Composing() && (input.Shortcut(0, ui.KeyEscape) || bar.Shortcut(0, ui.KeyEscape) || c.PageShortcut(0, ui.KeyEscape))
			if closeClicked || escapePressed {
				f.Close()
			}
		})

		// Right cluster: controlled earlier-history prompt when current window
		// has no matches and earlier pages exist, or friendly errcopy feedback.
		if m.Snapshot.HistoryPageErr != nil {
			ui.Row(c).Shrink(0).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, m.Snapshot.HistoryPageErr.SentenceText()).
					FontSize(theme.InterfaceSize(12)).
					TextColor(t.MutedForeground).
					SingleLine()
				if ShowLoadEarlier(m.Snapshot) && m.OnLoadEarlier != nil {
					retryLabel := i18n.Pick("重试加载", "Retry")
					if coss.Button(c, retryLabel, coss.ButtonOptions{
						Variant:  coss.ButtonGhost,
						Size:     coss.ButtonXS,
						Key:      "chat-find-load-earlier-retry",
						Disabled: m.Snapshot.HistoryPageBusy,
					}).Clicked() {
						f.continueAfterLoad = true
						f.loadBaselineCount = len(visible)
						history.load(m)
					}
				}
			})
		} else if queryTrimmed != "" && len(matches) == 0 && ShowLoadEarlier(m.Snapshot) && m.OnLoadEarlier != nil {
			ui.Row(c).Shrink(0).Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.Pick("当前窗口无匹配", "No matches in loaded history")).
					FontSize(theme.InterfaceSize(12)).
					TextColor(t.MutedForeground).
					SingleLine()
				btnLabel := i18n.Pick("加载更早历史继续查找", "Load earlier history to search")
				if m.Snapshot.HistoryPageBusy {
					btnLabel = i18n.T(i18n.KeyChatLoadEarlierBusy)
				}
				if coss.Button(c, btnLabel, coss.ButtonOptions{
					Variant:  coss.ButtonGhost,
					Size:     coss.ButtonXS,
					Key:      "chat-find-load-earlier",
					Disabled: m.Snapshot.HistoryPageBusy,
				}).Clicked() {
					f.continueAfterLoad = true
					f.loadBaselineCount = len(visible)
					history.load(m)
				}
			})
		}
	})
}
