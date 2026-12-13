package chat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
)

const trajectoryRequestKind session.MessageKind = "trajectory-request"

func trajectoryHistoryMessages(snapshot session.ViewState) []session.Message {
	if len(snapshot.DurableTrajectoryMessages) > 0 || len(snapshot.StreamingTrajectoryTail) > 0 {
		out := make([]session.Message, 0, len(snapshot.DurableTrajectoryMessages)+len(snapshot.StreamingTrajectoryTail))
		out = append(out, snapshot.DurableTrajectoryMessages...)
		out = append(out, snapshot.StreamingTrajectoryTail...)
		return out
	}
	if snapshot.TrajectoryMessages != nil {
		return snapshot.TrajectoryMessages
	}
	return snapshot.FlatMessages()
}

func joinTrajectoryRequestEventsCompact(events []json.RawMessage) json.RawMessage {
	if len(events) == 0 {
		return nil
	}
	total := 2 + len(events) - 1
	for _, ev := range events {
		total += len(ev)
	}
	var buf bytes.Buffer
	buf.Grow(total)
	buf.WriteByte('[')
	for i, ev := range events {
		if i > 0 {
			buf.WriteByte(',')
		}
		trimmed := bytes.TrimSpace(ev)
		if len(trimmed) == 0 {
			buf.WriteString("null")
		} else {
			buf.Write(trimmed)
		}
	}
	buf.WriteByte(']')
	return buf.Bytes()
}

func trajectoryRequestSyntheticMessage(request session.TrajectoryRequest, includeRawEvents bool) session.Message {
	model := ""
	if request.ProviderMetadata != nil {
		model = request.ProviderMetadata.Provider + " / " + request.ProviderMetadata.Model
	}
	var raw json.RawMessage
	if includeRawEvents {
		raw = joinTrajectoryRequestEventsCompact(request.Events)
	}
	return session.Message{
		ID:               "request:" + request.ID,
		Seq:              request.StartSeq,
		Kind:             trajectoryRequestKind,
		Role:             "request",
		Body:             fmt.Sprintf("%s · %s", request.Purpose, request.Status),
		Raw:              raw,
		Model:            model,
		ConversationTurn: request.Turn,
		ConversationStep: request.Step,
		Streaming:        request.Status == "running",
		TrajectoryTime: &session.TrajectoryTiming{
			OperationID: request.ID,
			StartedAt:   request.StartedAt,
			CompletedAt: request.CompletedAt,
			Closed:      request.Status != "running",
		},
	}
}

func sortTrajectoryMessagesBySeq(out []session.Message) {
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Seq == 0 {
			return false
		}
		if out[j].Seq == 0 {
			return true
		}
		return out[i].Seq < out[j].Seq
	})
}

func trajectoryMessagesForBase(historyMsgs []session.Message, requests []session.TrajectoryRequest) []session.Message {
	out := make([]session.Message, 0, len(historyMsgs)+len(requests))
	out = append(out, historyMsgs...)
	for _, request := range requests {
		out = append(out, trajectoryRequestSyntheticMessage(request, false))
	}
	sortTrajectoryMessagesBySeq(out)
	return out
}

func trajectoryMessages(snapshot session.ViewState) []session.Message {
	historyMsgs := trajectoryHistoryMessages(snapshot)
	out := make([]session.Message, 0, len(historyMsgs)+len(snapshot.TrajectoryRequests))
	out = append(out, historyMsgs...)
	for _, request := range snapshot.TrajectoryRequests {
		out = append(out, trajectoryRequestSyntheticMessage(request, true))
	}
	sortTrajectoryMessagesBySeq(out)
	return out
}

func trajectoryRequestBodyJSON(r session.TrajectoryRequest) string {
	if trajectoryMemoStatsHook != nil {
		trajectoryMemoStatsHook.requestMarshals++
	}
	body, _ := json.MarshalIndent(r, "", "  ")
	return string(body)
}

func trajectoryRequestEventsJSON(r session.TrajectoryRequest) string {
	if trajectoryMemoStatsHook != nil {
		trajectoryMemoStatsHook.requestEventsMarshals++
	}
	events, _ := json.MarshalIndent(r.Events, "", "  ")
	return string(events)
}

func trajectoryRequestMatchesQuery(r session.TrajectoryRequest, lowerQuery string) bool {
	if strings.Contains(strings.ToLower(r.ID), lowerQuery) ||
		strings.Contains(strings.ToLower(r.Purpose), lowerQuery) ||
		strings.Contains(strings.ToLower(r.Status), lowerQuery) {
		return true
	}
	if r.ProviderMetadata != nil {
		if strings.Contains(strings.ToLower(r.ProviderMetadata.Provider), lowerQuery) ||
			strings.Contains(strings.ToLower(r.ProviderMetadata.Model), lowerQuery) {
			return true
		}
	}
	if len(r.Usage) > 0 && strings.Contains(strings.ToLower(string(r.Usage)), lowerQuery) {
		return true
	}
	for _, ev := range r.Events {
		if strings.Contains(strings.ToLower(string(ev)), lowerQuery) {
			return true
		}
	}
	return false
}

func trajectoryRequestBodies(snapshot session.ViewState, rowID string) (string, string) {
	for _, r := range snapshot.TrajectoryRequests {
		if "request:"+r.ID == rowID {
			return trajectoryRequestBodyJSON(r), trajectoryRequestEventsJSON(r)
		}
	}
	return "", ""
}
func paintTrajectoryLifecycleTabs(c *ui.Context, selected *string, available bool, accent, muted ui.Color) {
	if !available {
		return
	}
	ui.Row(c).Gap(design.Sp(1.5)).Children(func() {
		for _, tab := range []struct{ id, label string }{{"request", "Request"}, {"request-events", "Events"}} {
			ink := muted
			if *selected == tab.id {
				ink = accent
			}
			if coss.Button(c, "", coss.ButtonOptions{
				Variant: coss.ButtonGhost,
				Size:    coss.ButtonXS,
				Label:   tab.label,
				Content: func() { ui.Text(c, tab.label).FontSize(design.TextXS.Size).TextColor(ink) },
			}).Clicked() {
				*selected = tab.id
			}
		}
	})
}
