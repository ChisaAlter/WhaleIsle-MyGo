package chat

import (
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/ui"
	"sort"
	"strings"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets/diff"
	"whaleisle/internal/ui/widgets/markdown"
)

type trajectoryFoldState struct {
	turns, calls             map[string]bool
	globalTurns, globalCalls bool
	ready                    bool
}

func (s *trajectoryFoldState) rows(all []trajRow, query string, turns, calls bool) []trajRow {
	if !s.ready || s.globalTurns != turns {
		s.turns = map[string]bool{}
		s.globalTurns = turns
	}
	if !s.ready || s.globalCalls != calls {
		s.calls = map[string]bool{}
		s.globalCalls = calls
	}
	s.ready = true
	var out []trajRow
	turn := ""
	for i := 0; i < len(all); {
		row := all[i]
		key := trajectoryRowTurnKey(row)
		if key != "" && key != turn {
			turn = key
			fold, ok := s.turns[turn]
			if !ok {
				fold = turns
			}
			row.FoldKey = "turn:" + turn
			row.Folded = fold
			if fold {
				j := i + 1
				var (
					hiddenSteps     int
					hiddenToolCalls int
					hasStep         bool
					lastStep        session.Message
				)
				content := row.Full
				for j < len(all) {
					nextKey := trajectoryRowTurnKey(all[j])
					if nextKey != "" && nextKey != turn {
						break
					}
					child := all[j]
					if child.Kind == session.MessageKindTool && child.Source.EventType != "tool/result" {
						hiddenToolCalls++
					}
					if child.Role == "assistant" || child.Kind == session.MessageKindTool || child.Kind == session.MessageKindThinking {
						if !hasStep || !sameTrajectoryStep(lastStep, child.Source) {
							hiddenSteps++
							lastStep = child.Source
							hasStep = true
						}
					}
					appendTrajectoryContent(&content, child.Full)
					j++
				}
				hiddenRecords := j - (i + 1)
				row.HiddenRecords = hiddenRecords
				row.HiddenSteps = hiddenSteps
				row.HiddenToolCalls = hiddenToolCalls
				row.TurnSummary = formatTrajectoryTurnSummary(hiddenSteps, hiddenToolCalls, hiddenRecords)
				row.Full = content
				out = append(out, row)
				i = j
				continue
			}
			out = append(out, row)
			i++
			continue
		}
		if row.Role == "assistant" || row.Kind == session.MessageKindTool || row.Kind == session.MessageKindThinking {
			j := i + 1
			for j < len(all) && (all[j].Role == "assistant" || all[j].Kind == session.MessageKindTool || all[j].Kind == session.MessageKindThinking) && sameTrajectoryStep(all[i].Source, all[j].Source) {
				j++
			}
			key := row.ID
			fold, ok := s.calls[key]
			if !ok {
				fold = calls
			}
			group := row
			group.ID = key
			group.FoldKey = "call:" + key
			group.Folded = fold
			if fold {
				group.Role = "assistant-group"
				group.Kind = session.MessageKindText
				group.Output = trajectoryText("助手步骤", "Assistant step") + fmt.Sprintf(" · %d records", j-i)
				var content trajectoryContent
				for _, part := range all[i:j] {
					content.Input += part.Full.Input + "\n"
					content.Output += part.Full.Output + "\n"
					content.Think += part.Full.Think + "\n"
					content.Tools += part.Full.Tools + "\n"
					content.Raw += part.Full.Raw + "\n"
				}
				group.Full = content
			}
			if j-i > 1 || fold {
				out = append(out, group)
				if !fold {
					out = append(out, all[i+1:j]...)
				}
			} else {
				row.FoldKey = "call:" + key
				row.Folded = false
				out = append(out, row)
			}
			i = j
			continue
		}
		out = append(out, row)
		i++
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return out
	}
	// Searching is a full-record operation, independent of visual folding.
	out = out[:0]
	for _, r := range all {
		hay := strings.ToLower(r.Full.Input + " " + r.Full.Output + " " + r.Full.Think + " " + r.Full.Tools + " " + r.Full.Raw + " " + r.Model)
		if strings.Contains(hay, q) {
			out = append(out, r)
		}
	}
	return out
}
func trajectoryRowTurnKey(row trajRow) string {
	if row.TurnKey != "" {
		return row.TurnKey
	}
	// Legacy callers may supply rows before the ledger grouping pass.
	if row.Role == "user" && row.Kind == session.MessageKindText {
		return row.ID
	}
	return ""
}

func appendTrajectoryContent(dst *trajectoryContent, src trajectoryContent) {
	join := func(a, b string) string {
		if a == "" {
			return b
		}
		if b == "" {
			return a
		}
		return a + "\n" + b
	}
	dst.Input = join(dst.Input, src.Input)
	dst.Output = join(dst.Output, src.Output)
	dst.Think = join(dst.Think, src.Think)
	dst.Tools = join(dst.Tools, src.Tools)
	dst.Raw = join(dst.Raw, src.Raw)
}

func sameTrajectoryStep(a, b session.Message) bool {
	ta, sa, ka := trajectoryCoordinates(a)
	tb, sb, kb := trajectoryCoordinates(b)
	return !ka && !kb || ka && kb && ta == tb && sa == sb
}
func (s *trajectoryFoldState) toggle(row trajRow) {
	key := strings.TrimPrefix(row.FoldKey, "turn:")
	if strings.HasPrefix(row.FoldKey, "turn:") {
		s.turns[key] = !row.Folded
		return
	}
	key = strings.TrimPrefix(row.FoldKey, "call:")
	s.calls[key] = !row.Folded
}

// A record link is a semantic navigation, not just an inspector selection.
func (s *trajectoryFoldState) reveal(all []trajRow, id string) {
	target := -1
	for i, row := range all {
		if row.ID == id {
			target = i
			break
		}
	}
	if target < 0 {
		return
	}
	row := all[target]
	if row.TurnKey != "" {
		s.turns[row.TurnKey] = false
	}
	for i := target; i >= 0; i-- {
		if sameTrajectoryStep(all[i].Source, row.Source) && (all[i].Role == "assistant" || all[i].Kind == session.MessageKindTool || all[i].Kind == session.MessageKindThinking) {
			s.calls[all[i].ID] = false
		}
		if all[i].TurnKey != row.TurnKey {
			break
		}
	}
}

func trajectorySource(row trajRow) string {
	if len(row.Source.Raw) > 0 {
		return string(row.Source.Raw)
	}
	raw, _ := json.MarshalIndent(row.Source, "", "  ")
	return string(raw)
}
func trajectoryLinks(c *ui.Context, m TrajectoryModel, row trajRow, all []trajRow, selected *string) {
	source := row.Source
	callID, parentID := "", ""
	if source.Tool != nil {
		callID, parentID = source.Tool.CallID, source.Tool.ParentCallID
	}
	var wire struct {
		Data struct {
			CallID, ParentCallID string
			Call                 struct{ ID, ParentID string }
		}
	}
	_ = json.Unmarshal(source.Raw, &wire)
	if callID == "" {
		callID = wire.Data.CallID
	}
	if parentID == "" {
		parentID = wire.Data.ParentCallID
	}
	if callID == "" {
		part := session.ProjectToolMessages([]session.Message{source})
		if len(part) > 0 && part[0].Tool != nil {
			callID = part[0].Tool.CallID
			parentID = part[0].Tool.ParentCallID
		}
	}
	turn, step, known := transcriptEventCoordinates(source)
	targets := map[string]string{}
	for _, candidate := range all {
		if candidate.ID == row.ID {
			continue
		}
		msg := candidate.Source
		if msg.Tool != nil {
			if parentID != "" && msg.Tool.CallID == parentID {
				targets["Parent tool"] = candidate.ID
			}
			if callID != "" && msg.Tool.CallID == callID && msg.EventType == "tool/result" {
				targets["Result"] = candidate.ID
			}
		}
		if callID != "" {
			nodes := session.ProjectToolMessages([]session.Message{msg})
			if len(nodes) > 0 && nodes[0].Tool != nil {
				node := nodes[0].Tool
				if parentID != "" && node.CallID == parentID {
					targets["Parent tool"] = candidate.ID
				}
				if node.CallID == callID && msg.EventType == "tool/result" {
					targets["Result"] = candidate.ID
				}
			}
		}
		t, s, k := transcriptEventCoordinates(msg)
		if known && k && t == turn && s == step && msg.Role == "assistant" && msg.Kind == session.MessageKindText {
			targets["Assistant"] = candidate.ID
		}
	}
	for _, request := range m.Snapshot.TrajectoryRequests {
		if "request:"+request.ID == row.ID && request.ResultSeq != nil {
			for _, candidate := range all {
				if candidate.Source.Seq == *request.ResultSeq {
					targets["Result"] = candidate.ID
				}
			}
		}
	}
	if len(targets) == 0 {
		return
	}
	ui.Row(c).FillWidth().Wrap().Gap(design.Sp(1.5)).Children(func() {
		for _, label := range []string{"Assistant", "Parent tool", "Result"} {
			if id := targets[label]; id != "" {
				if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Label("Trajectory jump " + label).Clicked() {
					*selected = id
				}
			}
		}
	})
}

type trajectoryHistoryDiff struct {
	PromptBefore string
	PromptAfter  string
	PromptPatch  string
	ToolsBefore  string
	ToolsAfter   string
	ToolsPatch   string
}

type trajectoryHistoryDiffSection struct {
	id    string
	label string
	patch string
}

func (d trajectoryHistoryDiff) sections() []trajectoryHistoryDiffSection {
	var out []trajectoryHistoryDiffSection
	if d.PromptPatch != "" {
		out = append(out, trajectoryHistoryDiffSection{
			id:    "system-prompt",
			label: TrajectoryLocale("tab.systemPrompt"),
			patch: d.PromptPatch,
		})
	}
	if d.ToolsPatch != "" {
		out = append(out, trajectoryHistoryDiffSection{
			id:    "tools",
			label: TrajectoryLocale("tab.tools"),
			patch: d.ToolsPatch,
		})
	}
	return out
}

func (d trajectoryHistoryDiff) combinedPatch() string {
	sections := d.sections()
	if len(sections) == 0 {
		return ""
	}
	if len(sections) == 1 {
		return sections[0].patch
	}
	parts := make([]string, 0, len(sections))
	for _, section := range sections {
		parts = append(parts, fmt.Sprintf("--- %s ---\n%s", section.label, strings.TrimSpace(section.patch)))
	}
	return strings.Join(parts, "\n\n")
}

func marshalTrajectoryTools(header session.RequestInspectionHeader) string {
	if len(header.Tools) == 0 {
		return "[]"
	}
	raw, _ := json.MarshalIndent(header.Tools, "", "  ")
	return string(raw)
}

func trajectoryHistoryDiffForRow(snapshot session.ViewState, row trajRow) trajectoryHistoryDiff {
	var out trajectoryHistoryDiff

	// Resolve current and previous system prompt bodies at or before row.Source.Seq.
	var prompts []session.Message
	for _, msg := range trajectoryHistoryMessages(snapshot) {
		if row.Source.Seq > 0 && msg.Seq > row.Source.Seq {
			continue
		}
		if msg.Kind == session.MessageKindSystemPrompt {
			prompts = append(prompts, msg)
		}
		if row.Source.ID != "" && msg.ID == row.Source.ID {
			break
		}
	}
	if len(prompts) >= 2 {
		out.PromptBefore = prompts[len(prompts)-2].Body
		out.PromptAfter = prompts[len(prompts)-1].Body
		out.PromptPatch = trajectorySimpleDiff(out.PromptBefore, out.PromptAfter)
	}

	// Resolve current and previous historical request header tool declarations at or before row.Source.Seq.
	// Never fall back to a live tool catalog when historical request headers are missing.
	if row.Source.Seq > 0 && len(snapshot.TrajectoryRequestHeaders) > 0 {
		headers := append([]session.TrajectoryRequestHeader(nil), snapshot.TrajectoryRequestHeaders...)
		sort.SliceStable(headers, func(i, j int) bool { return headers[i].Seq < headers[j].Seq })
		index := -1
		for i, h := range headers {
			if h.Seq <= row.Source.Seq {
				index = i
			}
		}
		if index >= 1 {
			out.ToolsBefore = marshalTrajectoryTools(headers[index-1].Header)
			out.ToolsAfter = marshalTrajectoryTools(headers[index].Header)
			out.ToolsPatch = trajectorySimpleDiff(out.ToolsBefore, out.ToolsAfter)
		}
	}

	return out
}
func trajectorySimpleDiff(before, after string) string {
	if before == after {
		return ""
	}
	return diff.LineDiff(before, after)
}
func trajectoryUsage(snapshot session.ViewState, row trajRow) (session.TrajectoryRequest, map[string]float64, bool) {
	cumulative := map[string]float64{}
	var selected session.TrajectoryRequest
	found := false
	for _, request := range snapshot.TrajectoryRequests {
		if row.Source.Seq > 0 && request.StartSeq > row.Source.Seq {
			continue
		}
		var usage map[string]float64
		if json.Unmarshal(request.Usage, &usage) == nil {
			for k, v := range usage {
				cumulative[k] += v
			}
		}
		if "request:"+request.ID == row.ID {
			selected = request
			found = true
		}
	}
	return selected, cumulative, found
}

func trajectoryOptionsDetail(snapshot session.ViewState, row trajRow) string {
	for _, request := range snapshot.TrajectoryRequests {
		if "request:"+request.ID == row.ID {
			if request.ProviderMetadata != nil {
				raw, _ := json.MarshalIndent(request.ProviderMetadata, "", "  ")
				if len(raw) > 0 && string(raw) != "null" && string(raw) != "{}" {
					return string(raw)
				}
			}
		}
	}
	if len(row.Source.Raw) > 0 {
		var parsed map[string]any
		if json.Unmarshal(row.Source.Raw, &parsed) == nil {
			if opts, ok := parsed["options"]; ok && opts != nil {
				raw, _ := json.MarshalIndent(opts, "", "  ")
				return string(raw)
			}
		}
	}
	return ""
}

func trajectoryRowError(row trajRow) string {
	source := row.Source
	if source.Tool != nil && (source.Tool.State == "failed" || source.Tool.State == "error") {
		if source.Tool.Result != nil && source.Tool.Result.Body != "" {
			return source.Tool.Result.Body
		}
		if source.Body != "" {
			return source.Body
		}
	}
	if strings.Contains(strings.ToLower(source.EventType), "error") || strings.Contains(strings.ToLower(source.EventType), "fail") {
		if source.Body != "" {
			return source.Body
		}
	}
	if len(source.Raw) > 0 {
		var parsed map[string]any
		if json.Unmarshal(source.Raw, &parsed) == nil {
			if errVal, ok := parsed["error"]; ok && errVal != nil {
				switch e := errVal.(type) {
				case string:
					if strings.TrimSpace(e) != "" {
						return e
					}
				default:
					raw, _ := json.Marshal(e)
					return string(raw)
				}
			}
		}
	}
	return ""
}

func trajectoryProgramAvailable(source session.Message) bool {
	name := source.Body
	if source.Tool != nil {
		name = source.Tool.Name
	}
	var wire struct{ Data struct{ Name string } }
	_ = json.Unmarshal(source.Raw, &wire)
	if wire.Data.Name != "" {
		name = wire.Data.Name
	}
	return name == "run_code"
}
func trajectoryNativeDetail(c *ui.Context, m TrajectoryModel, row trajRow, all []trajRow, tab string, selected *string, fg, muted, field, accent ui.Color) (bool, string) {
	style := transcriptMarkdownStyle(fg, muted, field, accent, ui.Color{}, 13, darkSurface(muted), muted)
	renderedImages := map[string]bool{}
	style.RenderImage = func(ctx *ui.Context, ref, alt string) bool {
		renderedImages[ref] = true
		ImageInlineView(ctx, ref, fg, muted, m.OnOpenImage)
		return true
	}
	source := row.Source
	switch tab {
	case "result":
		return trajectoryToolResultView(c, source, fg, muted, m.OnOpenImage, m.LineWrap)
	case "source":
		body := trajectorySource(row)
		trajectoryPayloadView(c, "source:"+row.ID, body, fg, muted, m.LineWrap)
		return true, body
	case "raw":
		body := strings.Join([]string{row.Full.Input, row.Full.Output, row.Full.Think, row.Full.Tools}, "\n")
		if source.Body != "" {
			body = source.Body
		}
		trajectoryPayloadView(c, "raw:"+row.ID, body, fg, muted, m.LineWrap)
		return true, body
	case "options":
		opts := trajectoryOptionsDetail(m.Snapshot, row)
		if opts == "" {
			msg := TrajectoryLocale("options.notRecorded")
			ui.Text(c, msg).TextColor(muted)
			return true, msg
		}
		ui.Text(c, TrajectoryLocale("options.json")).FontSize(11).FontWeight(600).TextColor(muted)
		trajectoryPayloadView(c, "options:"+row.ID, opts, fg, muted, m.LineWrap)
		return true, opts
	case "program":
		args := source.Args
		if source.Tool != nil {
			args = source.Tool.Arguments
		}
		program, present := toolCodeProgram(args)
		if !present {
			ui.Text(c, trajectoryText("没有已记录程序", "No recorded program")).TextColor(muted)
			return true, ""
		}
		root := ui.Column(c.Key("trajectory-program:" + row.ID)).FillWidth().Gap(design.Sp(1.5))
		jsonMode := ui.Local(root, "json", func() bool { return false })
		root.Children(func() {
			ui.Row(c).Gap(design.Sp(1.5)).Children(func() {
				label := trajectoryText("JSON 参数", "JSON arguments")
				if *jsonMode {
					label = trajectoryText("程序源码", "Program source")
				}
				if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
					*jsonMode = !*jsonMode
				}
				if coss.Button(c, trajectoryText("复制程序", "Copy program"), coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
					c.Services().WriteClipboard(program)
				}
			})
			if *jsonMode {
				trajectoryPayloadView(c, "program-json:"+row.ID, args, fg, muted, m.LineWrap)
			} else {
				if m.LineWrap == nil {
					markdown.ToolCodeBlock(c, "typescript", program, style, 0)
				} else {
					markdown.ToolCodeBlockWithWrap(c, "typescript", program, style, 0, m.LineWrap.Default, m.LineWrap.Changed)
				}
			}
		})
		return true, program
	case "history-diff":
		t := design.For(c)
		hd := trajectoryHistoryDiffForRow(m.Snapshot, row)
		sections := hd.sections()
		if len(sections) == 0 {
			ui.Text(c, trajectoryText("已加载历史中没有变化", "No change in loaded history")).TextColor(t.MutedForeground)
			return true, ""
		}
		diffStyle := diff.Style{
			FontSize: 12,
			FG:       t.Foreground,
			Muted:    t.MutedForeground,
			Add:      t.SuccessForeground,
			Del:      t.DestructiveForeground,
			Hunk:     t.Primary,
		}
		ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Children(func() {
			for _, section := range sections {
				ui.Column(c.Key("history-diff-" + section.id)).FillWidth().MinWidth(0).Gap(design.Sp(1)).Children(func() {
					ui.Text(c, section.label).FontSize(theme.InterfaceSize(11)).FontWeight(600).TextColor(t.MutedForeground)
					diff.View(c, section.patch, diffStyle)
				})
			}
		})
		return true, hd.combinedPatch()
	case "usage":
		request, cumulative, found := trajectoryUsage(m.Snapshot, row)
		var reqUsage map[string]float64
		if found && len(request.Usage) > 0 {
			_ = json.Unmarshal(request.Usage, &reqUsage)
		}
		inTok := reqUsage["input"] + reqUsage["inputTokens"]
		outTok := reqUsage["output"] + reqUsage["outputTokens"]
		reasonTok := reqUsage["reasoning"] + reqUsage["reasoningTokens"]
		if !found {
			reasonTok = cumulative["reasoning"] + cumulative["reasoningTokens"]
		}
		summaryLine := fmt.Sprintf("%s: %.0f tok · %s: %.0f tok · %s: %.0f tok",
			TrajectoryLocale("usage.input"), inTok,
			TrajectoryLocale("usage.output"), outTok,
			TrajectoryLocale("usage.reasoning"), reasonTok,
		)
		ui.Column(c).FillWidth().Gap(design.Sp(1)).Children(func() {
			ui.Text(c, TrajectoryLocale("usage.thisRequest")).FontSize(11).FontWeight(600).TextColor(muted)
			ui.Text(c, summaryLine).FontSize(12).TextColor(fg)
			if len(cumulative) > 0 {
				ui.Text(c, TrajectoryLocale("usage.sessionCumulative")).FontSize(11).FontWeight(600).TextColor(muted)
				ui.Text(c, fmt.Sprintf("%s: %.0f tok", TrajectoryLocale("usage.total"), cumulative["total"]+cumulative["totalTokens"])).FontSize(12).TextColor(fg)
			}
		})
		if !found {
			ui.Text(c, TrajectoryLocale("usage.notReported")).TextColor(muted)
			return true, summaryLine
		}
		body, _ := json.MarshalIndent(map[string]any{"request": json.RawMessage(request.Usage), "cumulativeThroughRequest": cumulative}, "", "  ")
		trajectoryPayloadView(c, "usage:"+row.ID, string(body), fg, muted, m.LineWrap)
		return true, string(body)
	case "overview", "preview":
		trajectoryLinks(c, m, row, all, selected)
		root := ui.Column(c.Key("trajectory-preview:" + row.ID)).FillWidth().Gap(design.Sp(1.5))
		thinking := ui.Local(root, "thinking", func() bool { return true })
		body := source.Body
		if body == "" {
			body = strings.Join([]string{row.Full.Input, row.Full.Output, row.Full.Tools}, "\n")
		}
		errText := trajectoryRowError(row)
		root.Children(func() {
			if errText != "" {
				ui.Text(c, TrajectoryLocale("details.error")).FontSize(11).FontWeight(600).TextColor(muted)
				ui.Text(c, errText).FontSize(12).TextColor(fg).Selectable()
			}
			if source.Kind == session.MessageKindTool {
				ui.Text(c, TrajectoryLocale("details.toolCalls")).FontSize(11).FontWeight(600).TextColor(muted)
			}
			if source.Role == "user" {
				content := session.UserMessageContent(source)
				if content.Structured {
					if len(content.Attachments) > 0 {
						ui.Text(c, TrajectoryLocale("attachment.list")).FontSize(11).FontWeight(600).TextColor(muted)
						for idx := range content.Attachments {
							ui.Text(c, FormatTrajectoryAttachmentImageIndex(idx+1)).FontSize(11).TextColor(muted)
						}
					}
					userContentAttachments(c, content.Attachments, fg, muted, field, field, m.OnOpenImage)
					userReferenceText(c, content.Text, 13, fg, muted, nil, userReferenceFacts{Interactive: false, Occurrence: m.Snapshot.SelectedID + ":" + row.ID})
					for index, block := range content.ExtraBlocks {
						userExtraBlockView(c.Key(index), block, fg, muted)
					}
					return
				}
			}
			if painted, text := trajectoryToolResultView(c, source, fg, muted, m.OnOpenImage, m.LineWrap); painted {
				body = text
				return
			}
			if row.Full.Think != "" {
				if coss.Button(c, trajectoryText("思考", "Thinking"), coss.ButtonOptions{Variant: coss.ButtonGhost, Size: coss.ButtonXS}).Clicked() {
					*thinking = !*thinking
				}
				if *thinking {
					markdown.View(c, row.Full.Think, style)
				}
			}
			markdown.View(c, body, style)
			refs := session.ImageRefs(body)
			if source.ImageRef != "" {
				refs = append(refs, source.ImageRef)
			}
			refs = append(refs, trajectoryStructuredImageRefs(source)...)
			if len(refs) > 0 || len(source.Files) > 0 {
				ui.Text(c, TrajectoryLocale("attachment.list")).FontSize(11).FontWeight(600).TextColor(muted)
				for idx := range refs {
					ui.Text(c, FormatTrajectoryAttachmentImageIndex(idx+1)).FontSize(11).TextColor(muted)
				}
				for _, f := range source.Files {
					ui.Text(c, f).FontSize(11).TextColor(muted)
				}
			}
			seen := map[string]bool{}
			for _, ref := range refs {
				if ref != "" && !seen[ref] && !renderedImages[ref] {
					seen[ref] = true
					ImageInlineView(c, ref, fg, muted, m.OnOpenImage)
				}
			}
		})
		return true, body
	case "timing":
		unix := ui.Local(c.Root(), "trajectory-unix-time", func() bool { return false })
		label := trajectoryText("显示 Unix 时间戳", "Show Unix timestamp")
		if *unix {
			label = trajectoryText("显示本地时间", "Show local time")
		}
		if coss.Button(c, label, coss.ButtonOptions{Variant: coss.ButtonOutline, Size: coss.ButtonXS}).Clicked() {
			*unix = !*unix
		}
		body := trajectoryTimingDetail(row)
		if *unix {
			replace := func(ms float64) { body = strings.ReplaceAll(body, formatEventTime(ms), fmt.Sprintf("%.3f", ms/1000)) }
			if row.EventTime > 0 {
				replace(row.EventTime)
			}
			if row.Timing != nil {
				if row.Timing.StartedAt != nil {
					replace(*row.Timing.StartedAt)
				}
				if row.Timing.CompletedAt != nil {
					replace(*row.Timing.CompletedAt)
				}
			}
		}
		ui.Text(c, body).FontSize(12).TextColor(fg).Selectable()
		return true, body
	}
	return false, ""
}

// Canonical structured image blocks are projected only through content seats,
// never by interpreting arbitrary tool arguments as filesystem paths.
func trajectoryStructuredImageRefs(msg session.Message) []string {
	var root any
	if json.Unmarshal(msg.Raw, &root) != nil {
		return nil
	}
	var refs []string
	var visit func(any)
	visit = func(value any) {
		switch x := value.(type) {
		case []any:
			for _, v := range x {
				visit(v)
			}
		case map[string]any:
			if x["type"] == "image" {
				if a, ok := x["attachment"].(map[string]any); ok {
					if id, ok := a["attachmentId"].(string); ok && id != "" {
						refs = append(refs, "attachment:"+id)
					}
				}
			}
			for _, key := range []string{"data", "message", "result", "content"} {
				if v, ok := x[key]; ok {
					visit(v)
				}
			}
		}
	}
	visit(root)
	return refs
}

// Tool-result image blocks belong to the rendered result as well as its
// overview. Keep their canonical references live even before any Chat read,
// and leave text/foreign blocks in their original order beside those images.
func trajectoryToolResultView(c *ui.Context, source session.Message, fg, muted ui.Color, onOpen func(string), prefs *TrajectoryLineWrap) (bool, string) {
	if source.Tool != nil && source.Tool.Result != nil {
		source = *source.Tool.Result
	}
	result, ok := terminalModelReadResult(&source)
	if !ok {
		return false, ""
	}
	content, ok := contextRawArray(result.content)
	if !ok {
		return false, ""
	}
	refs := make(map[int]string)
	for index, raw := range content {
		block, valid := terminalModelObject(raw)
		if !valid {
			continue
		}
		kind, _ := terminalModelString(block["type"])
		if kind != "image" {
			continue
		}
		attachment, valid := terminalModelObject(block["attachment"])
		if !valid {
			continue
		}
		if id, valid := terminalModelString(attachment["attachmentId"]); valid && id != "" {
			refs[index] = "attachment:" + id
		}
	}
	if len(refs) == 0 {
		return false, ""
	}
	ui.Column(c).FillWidth().MinWidth(0).Gap(design.Sp(2)).Selectable().Children(func() {
		ui.Text(c, TrajectoryLocale("attachment.list")).FontSize(11).FontWeight(600).TextColor(muted)
		imgIdx := 0
		for index, raw := range content {
			if ref := refs[index]; ref != "" {
				imgIdx++
				ui.Text(c, FormatTrajectoryAttachmentImageIndex(imgIdx)).FontSize(11).TextColor(muted)
				ImageInlineView(c.Key(index), ref, fg, muted, onOpen)
				continue
			}
			block, _ := terminalModelObject(raw)
			kind, _ := terminalModelString(block["type"])
			text, valid := terminalModelString(block["text"])
			if kind != "text" || !valid {
				text = contextFormattedJSON(raw)
			}
			if text != "" {
				ctx := c.Key(index)
				trajectoryWrapBody(ctx, prefs, true, func(wrap bool) {
					view := ui.Text(ctx, text).MinWidth(0).Font(theme.RenderPreferences().Code.Family).
						FontSize(13).FixedLineHeight(20).TextColor(fg).Selectable()
					if wrap {
						view.FillWidth()
					} else {
						view.NoWrap()
					}
				})
			}
		}
	})
	return true, toolResultBlocksText(content, false)
}
