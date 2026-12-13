package chat

import (
	"encoding/json"
	"sort"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

func findTrajectoryHeaderBeforeSeq(sortedHeaders []session.TrajectoryRequestHeader, seq float64) int {
	if len(sortedHeaders) == 0 {
		return -1
	}
	pos := sort.Search(len(sortedHeaders), func(i int) bool {
		return sortedHeaders[i].Seq >= seq
	})
	if pos == 0 {
		return -1
	}
	idx := pos - 1
	targetSeq := sortedHeaders[idx].Seq
	for idx > 0 && sortedHeaders[idx-1].Seq == targetSeq {
		idx--
	}
	return idx
}

func trajectoryRequestPayloadAvailability(base *trajectoryBaseMemo, rowID string) (hasSchema, hasHeader bool, headerIdx, schemaToolIdx int) {
	if base == nil || rowID == "" || len(base.sortedHeaders) == 0 {
		return false, false, -1, -1
	}
	histIdx, ok := base.historyMsgByID[rowID]
	if !ok || histIdx < 0 || histIdx >= len(base.historyMsgs) {
		return false, false, -1, -1
	}
	source := base.historyMsgs[histIdx]
	if source.Seq <= 0 {
		return false, false, -1, -1
	}
	seq := source.Seq
	name := ""
	callID := ""
	if source.Tool != nil {
		callID = source.Tool.CallID
	} else if meta, ok := base.toolIndex.byRowID[rowID]; ok {
		callID = meta.callID
	}
	if callID != "" {
		if cm, ok := base.toolIndex.callMetaByCallID[callID]; ok {
			seq = cm.rootSeq
			if !cm.hasCall {
				return false, false, -1, -1
			}
			name = cm.toolName
		}
	}
	headerIdx = findTrajectoryHeaderBeforeSeq(base.sortedHeaders, seq)
	if headerIdx < 0 {
		return false, false, -1, -1
	}
	hasHeader = true
	schemaToolIdx = -1
	if name != "" {
		tools := base.sortedHeaders[headerIdx].Header.Tools
		for i := range tools {
			if tools[i].Name == name {
				schemaToolIdx = i
				hasSchema = true
				break
			}
		}
	}
	return hasSchema, hasHeader, headerIdx, schemaToolIdx
}

func trajectoryMarshalRequestHeader(base *trajectoryBaseMemo, headerIdx int) string {
	if base == nil || headerIdx < 0 || headerIdx >= len(base.sortedHeaders) {
		return ""
	}
	if trajectoryMemoStatsHook != nil {
		trajectoryMemoStatsHook.headerMarshals++
	}
	raw, _ := json.MarshalIndent(&base.sortedHeaders[headerIdx], "", "  ")
	return string(raw)
}

func trajectoryMarshalToolSchema(base *trajectoryBaseMemo, headerIdx, toolIdx int) string {
	if base == nil || headerIdx < 0 || headerIdx >= len(base.sortedHeaders) {
		return ""
	}
	tools := base.sortedHeaders[headerIdx].Header.Tools
	if toolIdx < 0 || toolIdx >= len(tools) {
		return ""
	}
	if trajectoryMemoStatsHook != nil {
		trajectoryMemoStatsHook.schemaMarshals++
	}
	raw, _ := json.MarshalIndent(tools[toolIdx], "", "  ")
	return string(raw)
}

func trajectoryRequestPayloads(snapshot session.ViewState, rowID string) (schema, header string) {
	var base trajectoryBaseMemo
	base.ensure(snapshot, "")
	hasSchema, hasHeader, headerIdx, schemaToolIdx := trajectoryRequestPayloadAvailability(&base, rowID)
	if !hasHeader {
		return "", ""
	}
	header = trajectoryMarshalRequestHeader(&base, headerIdx)
	if hasSchema {
		schema = trajectoryMarshalToolSchema(&base, headerIdx, schemaToolIdx)
	}
	return schema, header
}

func paintTrajectoryRequestTabs(c *ui.Context, selected *string, hasSchema, hasHeader bool, accent, muted ui.Color) {
	if !hasSchema && !hasHeader {
		return
	}
	ui.Row(c).Gap(design.Sp(1.5)).Children(func() {
		for _, tab := range []struct {
			id, label string
			available bool
		}{
			{"schema", "Schema", hasSchema},
			{"request-header", "Request header", hasHeader},
		} {
			if !tab.available {
				continue
			}
			ink := muted
			if *selected == tab.id {
				ink = accent
			}
			if coss.Button(c, "", coss.ButtonOptions{
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonXS,
				Label:   tab.label,
				Content: func() { ui.Text(c, tab.label).FontSize(theme.InterfaceSize(11)).TextColor(ink) },
			}).Clicked() {
				*selected = tab.id
			}
		}
	})
}
