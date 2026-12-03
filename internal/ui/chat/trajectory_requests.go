package chat

import (
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/ui"
	"sort"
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
	if len(snapshot.DurableMessages) > 0 || len(snapshot.StreamingTail) > 0 {
		out := make([]session.Message, 0, len(snapshot.DurableMessages)+len(snapshot.StreamingTail))
		out = append(out, snapshot.DurableMessages...)
		out = append(out, snapshot.StreamingTail...)
		return out
	}
	return snapshot.Messages
}

func trajectoryMessages(snapshot session.ViewState) []session.Message {
	out := append([]session.Message(nil), trajectoryHistoryMessages(snapshot)...)
	for _, request := range snapshot.TrajectoryRequests {
		body, _ := json.MarshalIndent(request, "", "  ")
		raw, _ := json.Marshal(request.Events)
		model := ""
		if request.ProviderMetadata != nil {
			model = request.ProviderMetadata.Provider + " / " + request.ProviderMetadata.Model
		}
		out = append(out, session.Message{ID: "request:" + request.ID, Seq: request.StartSeq, Kind: trajectoryRequestKind, Role: "request", Body: fmt.Sprintf("%s · %s", request.Purpose, request.Status), Args: string(body), Raw: raw, Model: model,
			ConversationTurn: request.Turn, ConversationStep: request.Step,
			Streaming: request.Status == "running", TrajectoryTime: &session.TrajectoryTiming{OperationID: request.ID, StartedAt: request.StartedAt, CompletedAt: request.CompletedAt, Closed: request.Status != "running"}})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Seq == 0 {
			return false
		}
		if out[j].Seq == 0 {
			return true
		}
		return out[i].Seq < out[j].Seq
	})
	return out
}
func trajectoryRequestBodies(snapshot session.ViewState, rowID string) (string, string) {
	for _, r := range snapshot.TrajectoryRequests {
		if "request:"+r.ID == rowID {
			body, _ := json.MarshalIndent(r, "", "  ")
			events, _ := json.MarshalIndent(r.Events, "", "  ")
			return string(body), string(events)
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
