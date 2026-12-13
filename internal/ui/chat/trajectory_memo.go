package chat

import (
	"encoding/json"
	"fmt"
	"sort"

	"whaleisle/internal/store/session"
)

const (
	trajectoryFoldKindNone uint8 = iota
	trajectoryFoldKindTurn
	trajectoryFoldKindCall
)

// trajectoryMemoStats is an optional test-only instrumentation sink.
// It remains nil in production so steady frames incur zero overhead.
type trajectoryMemoStats struct {
	baseRebuilds          int
	ledgerRebuilds        int
	toolProjections       int
	headerSorts           int
	schemaMarshals        int
	headerMarshals        int
	requestMarshals       int
	requestEventsMarshals int
	historyDiffComputes   int
	lineDiffCalls         int
}

var trajectoryMemoStatsHook *trajectoryMemoStats

type trajectoryMsgSliceFP struct {
	n             int
	firstPtr      *session.Message
	lastPtr       *session.Message
	firstID       string
	firstSeq      float64
	lastID        string
	lastSeq       float64
	lastBodyLen   int
	lastRawLen    int
	lastStreaming bool
}

func makeTrajectoryMsgSliceFP(s []session.Message) trajectoryMsgSliceFP {
	n := len(s)
	if n == 0 {
		return trajectoryMsgSliceFP{}
	}
	first := &s[0]
	last := &s[n-1]
	return trajectoryMsgSliceFP{
		n:             n,
		firstPtr:      first,
		lastPtr:       last,
		firstID:       first.ID,
		firstSeq:      first.Seq,
		lastID:        last.ID,
		lastSeq:       last.Seq,
		lastBodyLen:   len(last.Body),
		lastRawLen:    len(last.Raw),
		lastStreaming: last.Streaming,
	}
}

type trajectoryReqSliceFP struct {
	n             int
	firstPtr      *session.TrajectoryRequest
	lastPtr       *session.TrajectoryRequest
	firstID       string
	lastID        string
	lastStatus    string
	lastEventsLen int
	lastCompleted bool
}

func makeTrajectoryReqSliceFP(s []session.TrajectoryRequest) trajectoryReqSliceFP {
	n := len(s)
	if n == 0 {
		return trajectoryReqSliceFP{}
	}
	first := &s[0]
	last := &s[n-1]
	return trajectoryReqSliceFP{
		n:             n,
		firstPtr:      first,
		lastPtr:       last,
		firstID:       first.ID,
		lastID:        last.ID,
		lastStatus:    last.Status,
		lastEventsLen: len(last.Events),
		lastCompleted: last.CompletedAt != nil,
	}
}

type trajectoryHeaderSliceFP struct {
	n            int
	firstPtr     *session.TrajectoryRequestHeader
	lastPtr      *session.TrajectoryRequestHeader
	firstSeq     float64
	lastSeq      float64
	lastToolsLen int
}

func makeTrajectoryHeaderSliceFP(s []session.TrajectoryRequestHeader) trajectoryHeaderSliceFP {
	n := len(s)
	if n == 0 {
		return trajectoryHeaderSliceFP{}
	}
	first := &s[0]
	last := &s[n-1]
	return trajectoryHeaderSliceFP{
		n:            n,
		firstPtr:     first,
		lastPtr:      last,
		firstSeq:     first.Seq,
		lastSeq:      last.Seq,
		lastToolsLen: len(last.Header.Tools),
	}
}

type trajectoryBaseKey struct {
	binding     string
	selectedID  string
	locale      string
	historyKey  session.ProjectionKey
	durableTraj trajectoryMsgSliceFP
	streamTraj  trajectoryMsgSliceFP
	trajMsgs    trajectoryMsgSliceFP
	trajMsgsNil bool
	durableMsgs trajectoryMsgSliceFP
	streamTail  trajectoryMsgSliceFP
	messages    trajectoryMsgSliceFP
	requests    trajectoryReqSliceFP
	headers     trajectoryHeaderSliceFP
}

func makeTrajectoryBaseKey(snapshot session.ViewState, locale string) trajectoryBaseKey {
	return trajectoryBaseKey{
		binding:     snapshot.PlanHistoryBinding,
		selectedID:  snapshot.SelectedID,
		locale:      locale,
		historyKey:  snapshot.HistoryProjectionKey(),
		durableTraj: makeTrajectoryMsgSliceFP(snapshot.DurableTrajectoryMessages),
		streamTraj:  makeTrajectoryMsgSliceFP(snapshot.StreamingTrajectoryTail),
		trajMsgs:    makeTrajectoryMsgSliceFP(snapshot.TrajectoryMessages),
		trajMsgsNil: snapshot.TrajectoryMessages == nil,
		durableMsgs: makeTrajectoryMsgSliceFP(snapshot.DurableMessages),
		streamTail:  makeTrajectoryMsgSliceFP(snapshot.StreamingTail),
		messages:    makeTrajectoryMsgSliceFP(snapshot.Messages),
		requests:    makeTrajectoryReqSliceFP(snapshot.TrajectoryRequests),
		headers:     makeTrajectoryHeaderSliceFP(snapshot.TrajectoryRequestHeaders),
	}
}

type trajectoryRowToolMeta struct {
	callID       string
	parentCallID string
	rootSeq      float64
	toolName     string
	hasCall      bool
}

type trajectoryToolCallMeta struct {
	rootSeq      float64
	toolName     string
	hasCall      bool
	parentCallID string
}

type trajectoryStepCoord struct {
	turn float64
	step float64
}

// trajectoryPairIDs tracks the last two distinct row IDs mapped to a key so
// O(1) lookup can exclude the currently selected row (candidate.ID != row.ID).
type trajectoryPairIDs struct {
	last string
	prev string
}

func (p *trajectoryPairIDs) record(id string) {
	if id == "" || id == p.last {
		return
	}
	p.prev = p.last
	p.last = id
}

func (p trajectoryPairIDs) pickExcluding(excludeID string) string {
	if p.last != "" && p.last != excludeID {
		return p.last
	}
	if p.prev != "" && p.prev != excludeID {
		return p.prev
	}
	return ""
}

type trajectoryToolIndex struct {
	byRowID           map[string]trajectoryRowToolMeta
	callMetaByCallID  map[string]trajectoryToolCallMeta
	callRowByCallID   map[string]trajectoryPairIDs
	resultRowByCallID map[string]trajectoryPairIDs
	assistantByCoord  map[trajectoryStepCoord]trajectoryPairIDs
}

type trajectorySystemPromptEntry struct {
	histIdx int
	msg     session.Message
}

type trajectoryBaseMemo struct {
	ready          bool
	gen            uint64
	key            trajectoryBaseKey
	historyMsgs    []session.Message
	allRows        []trajRow
	rowIndexByID   map[string]int
	rowIndexBySeq  map[float64]int
	historyMsgByID map[string]int
	systemPrompts  []trajectorySystemPromptEntry
	sortedHeaders  []session.TrajectoryRequestHeader
	requestByID    map[string]int
	toolIndex      trajectoryToolIndex
}

func trajectoryMessageID(msg session.Message) string {
	if msg.ID != "" {
		return msg.ID
	}
	return fmt.Sprintf("seq-%.0f", msg.Seq)
}

func buildTrajectoryToolIndex(historyMsgs []session.Message, allRows []trajRow) trajectoryToolIndex {
	idx := trajectoryToolIndex{
		byRowID:           make(map[string]trajectoryRowToolMeta),
		callMetaByCallID:  make(map[string]trajectoryToolCallMeta),
		callRowByCallID:   make(map[string]trajectoryPairIDs),
		resultRowByCallID: make(map[string]trajectoryPairIDs),
		assistantByCoord:  make(map[trajectoryStepCoord]trajectoryPairIDs),
	}

	if trajectoryMemoStatsHook != nil {
		trajectoryMemoStatsHook.toolProjections++
	}
	projected := session.ProjectToolMessages(historyMsgs)
	seen := make(map[*session.ToolCallView]bool)
	var stack []*session.ToolCallView
	for _, root := range projected {
		if root.Tool == nil {
			continue
		}
		stack = append(stack[:0], root.Tool)
		for len(stack) > 0 {
			call := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if call == nil || seen[call] {
				continue
			}
			seen[call] = true
			hasCall := call.Call != nil || call.State == "preparing"
			if call.CallID != "" {
				if _, exists := idx.callMetaByCallID[call.CallID]; !exists {
					idx.callMetaByCallID[call.CallID] = trajectoryToolCallMeta{
						rootSeq:      root.Seq,
						toolName:     call.Name,
						hasCall:      hasCall,
						parentCallID: call.ParentCallID,
					}
				}
				meta := trajectoryRowToolMeta{
					callID:       call.CallID,
					parentCallID: call.ParentCallID,
					rootSeq:      root.Seq,
					toolName:     call.Name,
					hasCall:      hasCall,
				}
				for _, ev := range call.Events {
					evID := trajectoryMessageID(ev)
					if _, exists := idx.byRowID[evID]; !exists {
						idx.byRowID[evID] = meta
					}
				}
			}
			stack = append(stack, call.Children...)
		}
	}

	for _, row := range allRows {
		msg := row.Source
		candCallID := ""
		if msg.Tool != nil && msg.Tool.CallID != "" {
			candCallID = msg.Tool.CallID
		} else if meta, ok := idx.byRowID[row.ID]; ok {
			candCallID = meta.callID
		}
		if candCallID != "" {
			pair := idx.callRowByCallID[candCallID]
			pair.record(row.ID)
			idx.callRowByCallID[candCallID] = pair
			if msg.EventType == "tool/result" {
				rpair := idx.resultRowByCallID[candCallID]
				rpair.record(row.ID)
				idx.resultRowByCallID[candCallID] = rpair
			}
		}
		if msg.Role == "assistant" && msg.Kind == session.MessageKindText {
			if t, s, k := transcriptEventCoordinates(msg); k {
				coord := trajectoryStepCoord{turn: t, step: s}
				apair := idx.assistantByCoord[coord]
				apair.record(row.ID)
				idx.assistantByCoord[coord] = apair
			}
		}
	}

	return idx
}

func (m *trajectoryBaseMemo) ensure(snapshot session.ViewState, locale string) {
	key := makeTrajectoryBaseKey(snapshot, locale)
	if m.ready && m.key == key {
		return
	}
	m.ready = true
	m.gen++
	m.key = key
	if trajectoryMemoStatsHook != nil {
		trajectoryMemoStatsHook.baseRebuilds++
	}

	m.historyMsgs = trajectoryHistoryMessages(snapshot)
	m.historyMsgByID = make(map[string]int, len(m.historyMsgs))
	m.systemPrompts = m.systemPrompts[:0]
	for i, msg := range m.historyMsgs {
		id := trajectoryMessageID(msg)
		if _, exists := m.historyMsgByID[id]; !exists {
			m.historyMsgByID[id] = i
		}
		if msg.Kind == session.MessageKindSystemPrompt {
			m.systemPrompts = append(m.systemPrompts, trajectorySystemPromptEntry{
				histIdx: i,
				msg:     msg,
			})
		}
	}

	m.requestByID = make(map[string]int, len(snapshot.TrajectoryRequests))
	for i, req := range snapshot.TrajectoryRequests {
		id := "request:" + req.ID
		if _, exists := m.requestByID[id]; !exists {
			m.requestByID[id] = i
		}
	}

	msgs := trajectoryMessagesForBase(m.historyMsgs, snapshot.TrajectoryRequests)
	m.allRows = trajectoryAllRows(msgs, "")

	m.rowIndexByID = make(map[string]int, len(m.allRows))
	m.rowIndexBySeq = make(map[float64]int, len(m.allRows))
	for i := range m.allRows {
		row := &m.allRows[i]
		if row.Kind == trajectoryRequestKind {
			if reqIdx, ok := m.requestByID[row.ID]; ok {
				row.requestIndex = reqIdx + 1
			}
		}
		if _, exists := m.rowIndexByID[row.ID]; !exists {
			m.rowIndexByID[row.ID] = i
		}
		if row.Source.Seq > 0 {
			m.rowIndexBySeq[row.Source.Seq] = i
		}
	}

	if len(snapshot.TrajectoryRequestHeaders) > 0 {
		m.sortedHeaders = append(make([]session.TrajectoryRequestHeader, 0, len(snapshot.TrajectoryRequestHeaders)), snapshot.TrajectoryRequestHeaders...)
		if trajectoryMemoStatsHook != nil {
			trajectoryMemoStatsHook.headerSorts++
		}
		sort.SliceStable(m.sortedHeaders, func(i, j int) bool {
			return m.sortedHeaders[i].Seq < m.sortedHeaders[j].Seq
		})
	} else {
		m.sortedHeaders = nil
	}

	m.toolIndex = buildTrajectoryToolIndex(m.historyMsgs, m.allRows)
}

func (m *trajectoryBaseMemo) findRow(id string) *trajRow {
	if id == "" {
		return nil
	}
	if idx, ok := m.rowIndexByID[id]; ok && idx >= 0 && idx < len(m.allRows) {
		return &m.allRows[idx]
	}
	return nil
}

type trajectoryLedgerKey struct {
	baseGen     uint64
	query       string
	turnsFold   bool
	callsFold   bool
	foldVersion uint64
	locale      string
}

type trajectoryLedgerMemo struct {
	ready        bool
	key          trajectoryLedgerKey
	rows         []trajRow
	rowIndexByID map[string]int
}

func (m *trajectoryLedgerMemo) ensure(base *trajectoryBaseMemo, folds *trajectoryFoldState, query string, turnsFold, callsFold bool, locale string, requests []session.TrajectoryRequest) []trajRow {
	folds.syncGlobals(turnsFold, callsFold)
	key := trajectoryLedgerKey{
		baseGen:     base.gen,
		query:       query,
		turnsFold:   turnsFold,
		callsFold:   callsFold,
		foldVersion: folds.version,
		locale:      locale,
	}
	if m.ready && m.key == key {
		return m.rows
	}
	m.ready = true
	m.key = key
	if trajectoryMemoStatsHook != nil {
		trajectoryMemoStatsHook.ledgerRebuilds++
	}

	folded := folds.rowsMode(base.allRows, query, turnsFold, callsFold, true, requests)
	m.rows = trajectoryLedgerRows(folded)
	m.rowIndexByID = make(map[string]int, len(m.rows))
	for i := range m.rows {
		if _, exists := m.rowIndexByID[m.rows[i].ID]; !exists {
			m.rowIndexByID[m.rows[i].ID] = i
		}
	}
	return m.rows
}

func (m *trajectoryLedgerMemo) findRow(id string) *trajRow {
	if id == "" {
		return nil
	}
	if idx, ok := m.rowIndexByID[id]; ok && idx >= 0 && idx < len(m.rows) {
		return &m.rows[idx]
	}
	return nil
}

type trajectoryInspectorKey struct {
	baseGen      uint64
	selectedID   string
	foldVersion  uint64
	detailFolded bool
	foldKind     uint8
	foldStart    int
	foldEnd      int
}

type trajectoryInspectorAvailability struct {
	hasSchema        bool
	hasHeader        bool
	headerIdx        int
	schemaToolIdx    int
	hasRequest       bool
	requestIdx       int
	programAvailable bool
	historyAvailable bool
}

type trajectoryInspectorMemo struct {
	ready              bool
	key                trajectoryInspectorKey
	detail             trajRow
	avail              trajectoryInspectorAvailability
	schemaValid        bool
	schemaPayload      string
	headerValid        bool
	headerPayload      string
	requestValid       bool
	requestPayload     string
	requestEventsValid bool
	requestEvents      string
	requestRawValid    bool
	requestRaw         json.RawMessage
	historyDiffValid   bool
	historyDiff        trajectoryHistoryDiff
}

func (m *trajectoryInspectorMemo) ensureSelection(base *trajectoryBaseMemo, snapshot session.ViewState, foldVersion uint64, rawRow trajRow) (*trajRow, trajectoryInspectorAvailability) {
	key := trajectoryInspectorKey{
		baseGen:      base.gen,
		selectedID:   rawRow.ID,
		foldVersion:  foldVersion,
		detailFolded: rawRow.Folded,
		foldKind:     rawRow.foldKind,
		foldStart:    rawRow.foldStart,
		foldEnd:      rawRow.foldEnd,
	}
	if m.ready && m.key == key {
		return &m.detail, m.avail
	}

	// Preserve already-computed payloads that depend only on (baseGen, selectedID).
	sameRow := m.ready && m.key.baseGen == key.baseGen && m.key.selectedID == key.selectedID
	if !sameRow {
		m.schemaValid = false
		m.schemaPayload = ""
		m.headerValid = false
		m.headerPayload = ""
		m.requestValid = false
		m.requestPayload = ""
		m.requestEventsValid = false
		m.requestEvents = ""
		m.requestRawValid = false
		m.requestRaw = nil
		m.historyDiffValid = false
		m.historyDiff = trajectoryHistoryDiff{}
	}

	m.ready = true
	m.key = key

	materialized := rawRow
	if materialized.foldKind != trajectoryFoldKindNone && materialized.foldStart >= 0 && materialized.foldEnd <= len(base.allRows) && materialized.foldStart < materialized.foldEnd {
		switch materialized.foldKind {
		case trajectoryFoldKindTurn:
			materialized.Full = buildFoldedTurnContent(base.allRows[materialized.foldStart], base.allRows[materialized.foldStart+1:materialized.foldEnd])
		case trajectoryFoldKindCall:
			materialized.Full = buildFoldedCallContent(base.allRows[materialized.foldStart:materialized.foldEnd])
		}
	}
	m.detail = trajectoryDetailRow(materialized)

	if !sameRow {
		hasSchema, hasHeader, headerIdx, schemaToolIdx := trajectoryRequestPayloadAvailability(base, m.detail.ID)
		reqIdx, hasRequest := base.requestByID[m.detail.ID]
		if !hasRequest {
			reqIdx = -1
		}
		programAvailable := trajectoryProgramAvailable(m.detail.Source)
		historyAvailable := m.detail.Source.Kind == session.MessageKindSystemPrompt || hasHeader
		m.avail = trajectoryInspectorAvailability{
			hasSchema:        hasSchema,
			hasHeader:        hasHeader,
			headerIdx:        headerIdx,
			schemaToolIdx:    schemaToolIdx,
			hasRequest:       hasRequest,
			requestIdx:       reqIdx,
			programAvailable: programAvailable,
			historyAvailable: historyAvailable,
		}
	}
	return &m.detail, m.avail
}

func (m *trajectoryInspectorMemo) schema(base *trajectoryBaseMemo) string {
	if !m.avail.hasSchema {
		return ""
	}
	if !m.schemaValid {
		m.schemaPayload = trajectoryMarshalToolSchema(base, m.avail.headerIdx, m.avail.schemaToolIdx)
		m.schemaValid = true
	}
	return m.schemaPayload
}

func (m *trajectoryInspectorMemo) header(base *trajectoryBaseMemo) string {
	if !m.avail.hasHeader {
		return ""
	}
	if !m.headerValid {
		m.headerPayload = trajectoryMarshalRequestHeader(base, m.avail.headerIdx)
		m.headerValid = true
	}
	return m.headerPayload
}

func (m *trajectoryInspectorMemo) requestBody(snapshot session.ViewState) string {
	if !m.avail.hasRequest || m.avail.requestIdx < 0 || m.avail.requestIdx >= len(snapshot.TrajectoryRequests) {
		return ""
	}
	if !m.requestValid {
		m.requestPayload = trajectoryRequestBodyJSON(snapshot.TrajectoryRequests[m.avail.requestIdx])
		m.requestValid = true
	}
	return m.requestPayload
}

func (m *trajectoryInspectorMemo) requestEventsBody(snapshot session.ViewState) string {
	if !m.avail.hasRequest || m.avail.requestIdx < 0 || m.avail.requestIdx >= len(snapshot.TrajectoryRequests) {
		return ""
	}
	if !m.requestEventsValid {
		m.requestEvents = trajectoryRequestEventsJSON(snapshot.TrajectoryRequests[m.avail.requestIdx])
		m.requestEventsValid = true
	}
	return m.requestEvents
}

func (m *trajectoryInspectorMemo) hydrateRequestDetail(snapshot session.ViewState, tab string) {
	if !m.avail.hasRequest || m.avail.requestIdx < 0 || m.avail.requestIdx >= len(snapshot.TrajectoryRequests) {
		return
	}
	switch tab {
	case "args", "result", "raw":
		body := m.requestBody(snapshot)
		m.detail.Output = body
		m.detail.RawHint = body
		m.detail.Full.Output = body
		m.detail.Source.Args = body
	case "source":
		if !m.requestRawValid {
			m.requestRaw = joinTrajectoryRequestEventsCompact(snapshot.TrajectoryRequests[m.avail.requestIdx].Events)
			m.requestRawValid = true
		}
		m.detail.Source.Raw = m.requestRaw
		m.detail.Full.Raw = string(m.requestRaw)
	}
}

func (m *trajectoryInspectorMemo) historyDiffFor(base *trajectoryBaseMemo) trajectoryHistoryDiff {
	if !m.historyDiffValid {
		m.historyDiff = trajectoryHistoryDiffWithBase(base, m.detail)
		m.historyDiffValid = true
	}
	return m.historyDiff
}
