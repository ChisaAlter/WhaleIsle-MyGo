package chat

import (
	"bytes"
	"encoding/json"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

type userReferenceRun struct {
	Text, Raw, Path, Kind string
}
type userReferenceFacts struct {
	Labels, Skills []string
	Interactive    bool
	Occurrence     string
	OpenSkill      func(string)
	OpenFile       func(string, func(error))
	Current        func() bool
}

type userFileReferenceState struct {
	request uint64
	failed  bool
}

func (s *userFileReferenceState) dismiss() { s.request++; s.failed = false }

func (s *userFileReferenceState) open(path string, start func(string, func(error)), current func() bool) {
	if start == nil || current != nil && !current() {
		return
	}
	s.request++
	request := s.request
	start(path, func(err error) {
		if s.request != request || current != nil && !current() {
			return
		}
		s.failed = err != nil
	})
}

func referenceCopy(en, zh string) string {
	return i18n.Pick(zh, en)
}

var userSessionReference = regexp.MustCompile(`^@\[([^\]\n]+)\]\(dsh-session:[^)\s]+\)`)

// Original user text is literal. Only complete reference spellings receive
// semantics; session/folder chips do not invent navigation. No discovery or
// filesystem resolution occurs while parsing or painting a historical entry.
func userReferenceRuns(text string, known ...userReferenceFacts) []userReferenceRun {
	var facts userReferenceFacts
	if len(known) > 0 {
		facts = known[0]
	}
	var runs []userReferenceRun
	var fence userTextFence
	offset, plain, codeStart := 0, 0, -1
	for _, line := range strings.SplitAfter(text, "\n") {
		inside := fence.marker != 0
		literal := fence.consumeLine(line)
		if literal && !inside {
			runs = append(runs, userReferenceRunsUnfenced(text[plain:offset], facts)...)
			codeStart = offset
		}
		offset += len(line)
		if literal && fence.marker == 0 {
			runs = append(runs, userReferenceRun{Text: text[codeStart:offset]})
			plain, codeStart = offset, -1
		}
	}
	if codeStart >= 0 {
		runs = append(runs, userReferenceRun{Text: text[codeStart:]})
	} else {
		runs = append(runs, userReferenceRunsUnfenced(text[plain:], facts)...)
	}
	return runs
}

func userReferenceRunsUnfenced(text string, facts userReferenceFacts) []userReferenceRun {
	var runs []userReferenceRun
	plain := 0
	for start := 0; start < len(text); {
		r, size := utf8.DecodeRuneInString(text[start:])
		if r != '@' && r != '/' {
			start += size
			continue
		}
		end, kind, label, target := start, "", "", ""
		if r == '/' {
			boundary := start == 0
			if start > 0 {
				previous, _ := utf8.DecodeLastRuneInString(text[:start])
				boundary = unicode.IsSpace(previous)
			}
			if boundary {
				for _, name := range facts.Skills {
					candidate := "/" + name
					if name == "" || !strings.HasPrefix(text[start:], candidate) {
						continue
					}
					end = start + len(candidate)
					if end < len(text) {
						next, _ := utf8.DecodeRuneInString(text[end:])
						if !unicode.IsSpace(next) {
							continue
						}
					}
					valid := true
					for _, c := range name {
						valid = valid && (c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-')
					}
					if valid {
						kind, label, target = "skill", candidate, name
						break
					}
				}
			}
			if kind == "" {
				start += size
				continue
			}
		} else if wire := userSessionReference.FindStringSubmatch(text[start:]); wire != nil {
			end, kind, label = start+len(wire[0]), "session", wire[1]
		}
		if kind == "" {
			for _, candidate := range facts.Labels {
				if candidate != "" && strings.HasPrefix(text[start+1:], candidate) && len(candidate) > len(label) {
					end, kind, label = start+1+len(candidate), "session", candidate
				}
			}
		}
		if kind == "" {
			boundary := start == 0
			if start > 0 {
				previous, _ := utf8.DecodeLastRuneInString(text[:start])
				boundary = unicode.IsSpace(previous)
			}
			if !boundary || strings.HasPrefix(text[start:], "@[") {
				start += size
				continue
			}
			if start+1 < len(text) && text[start+1] == '"' {
				if close := strings.IndexAny(text[start+2:], "\"\n"); close >= 0 && text[start+2+close] == '"' && close > 0 {
					end, target = start+3+close, text[start+2:start+2+close]
				}
			} else {
				end = start + 1
				for end < len(text) {
					next, n := utf8.DecodeRuneInString(text[end:])
					if unicode.IsSpace(next) {
						break
					}
					end += n
				}
				end -= len(text[start:end]) - len(strings.TrimRight(text[start:end], ".,;:!?，。；：！？、"))
				if end > start+1 {
					target = text[start+1 : end]
				}
			}
			if target != "" && !strings.ContainsAny(target, "\x00\r\n\"") {
				kind, label = "file", path.Base(strings.TrimRight(strings.ReplaceAll(target, `\`, "/"), "/"))
				if strings.HasSuffix(target, "/") {
					kind = "folder"
				}
			}
		}
		if kind == "" {
			start += size
			continue
		}
		if plain < start {
			runs = append(runs, userReferenceRun{Text: text[plain:start]})
		}
		runs = append(runs, userReferenceRun{Text: label, Raw: text[start:end], Path: target, Kind: kind})
		start, plain = end, end
	}
	if plain < len(text) {
		runs = append(runs, userReferenceRun{Text: text[plain:]})
	}
	return runs
}

func userReferenceText(c *ui.Context, text string, size float32, fg, muted ui.Color, open func(string), facts userReferenceFacts) {
	type failedReference struct {
		state    *userFileReferenceState
		path     string
		activate func()
	}
	var references []failedReference
	startFile := facts.OpenFile
	if startFile == nil && open != nil {
		startFile = func(path string, complete func(error)) { open(path); complete(nil) }
	}
	textContext := c
	if facts.Occurrence != "" {
		textContext = c.Key("user-text:" + facts.Occurrence)
	}
	rich := ui.RichText(textContext).Font(theme.ContextFont(c, theme.SkinProseFont).Family).FontSize(size).FixedLineHeight(size + 8).TextColor(fg).Selectable()
	type textRevision struct {
		Text       string
		Generation uint64
	}
	revision := ui.Local(rich, "secret-text-revision", func() textRevision { return textRevision{} })
	if revision.Text != text {
		revision.Text = text
		revision.Generation++
	}
	rich.Children(func() {
		for index, run := range visibleUserReferenceRuns(text, facts) {
			run := run
			if run.Kind == "secret" {
				type revealState struct {
					Raw        string
					Revealed   bool
					Generation uint64
				}
				revealed := ui.Local(rich, index, func() revealState { return revealState{} })
				if revealed.Raw != run.Raw || revealed.Generation != revision.Generation || !facts.Interactive {
					*revealed = revealState{Raw: run.Raw, Generation: revision.Generation}
				}
				display := run.Text
				if revealed.Revealed {
					display = run.Raw
				}
				ui.Text(c, display)
				if !facts.Interactive {
					continue
				}
				label := referenceCopy("Reveal credential", "显示凭据")
				if revealed.Revealed {
					label = referenceCopy("Hide credential", "隐藏凭据")
				}
				control := ui.Text(c, " ◉ ").Label(label).Tooltip(label).TextColor(muted).Cursor(ui.CursorPointer).Focusable().Role(ui.RoleButton)
				if control.Clicked() || control.Shortcut(0, ui.KeyEnter) || control.Shortcut(0, ui.KeySpace) {
					revealed.Revealed = !revealed.Revealed
				}
				continue
			}
			el := ui.Text(c, run.Text)
			if run.Kind == "" {
				continue
			}
			el = el.Tooltip(run.Raw).TextColor(muted)
			if run.Kind == "file" && startFile != nil {
				el = el.Label(run.Text).Cursor(ui.CursorPointer).Focusable().Role(ui.RoleLink).Underline()
				state := ui.Local(el, "file-open:"+run.Raw, func() userFileReferenceState { return userFileReferenceState{} })
				activate := func() { state.open(run.Path, startFile, facts.Current) }
				references = append(references, failedReference{state: state, path: run.Path, activate: activate})
				if el.Clicked() || el.Shortcut(0, ui.KeyEnter) || el.Shortcut(0, ui.KeySpace) {
					activate()
				}
			}
			if run.Kind == "skill" && facts.OpenSkill != nil {
				el = el.Label(run.Text).Cursor(ui.CursorPointer).Focusable().Role(ui.RoleLink).Underline()
				if el.Clicked() || el.Shortcut(0, ui.KeyEnter) || el.Shortcut(0, ui.KeySpace) {
					facts.OpenSkill(run.Path)
				}
			}
		}
	})
	t := design.For(c)
	for index, reference := range references {
		if !reference.state.failed || facts.Current != nil && !facts.Current() {
			continue
		}
		visible := true
		coss.Dialog(c, &visible, coss.DialogOptions{
			Key:           index,
			MaxWidth:      420,
			Title:         referenceCopy("Couldn’t open file", "无法打开文件"),
			FooterVariant: coss.FooterBare,
			Footer: func() {
				if coss.Button(c, referenceCopy("Close", "关闭"), coss.ButtonOptions{Variant: coss.ButtonOutline}).Clicked() {
					visible = false
				}
				if coss.Button(c, referenceCopy("Retry", "重试"), coss.ButtonOptions{Variant: coss.ButtonDefault}).Clicked() {
					reference.activate()
				}
			},
		}, func() {
			ui.Text(c, reference.path).FontSize(design.TextSM.Size).TextColor(t.MutedForeground).Selectable()
		})
		if !visible {
			reference.state.dismiss()
		}
	}
}

var userMessageContextMemo struct {
	sync.Mutex
	key    session.ProjectionKey
	skills map[float64][]string
	refs   map[float64][]string
}

func parseSessionReferenceLabels(raw json.RawMessage) ([]string, bool) {
	var event struct {
		Data struct {
			Source  json.RawMessage `json:"source"`
			Message *struct {
				Source json.RawMessage `json:"source"`
			} `json:"message"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return nil, false
	}
	sourceRaw := event.Data.Source
	if event.Data.Message != nil {
		sourceRaw = event.Data.Message.Source
	}
	var source struct {
		Kind       string `json:"kind"`
		References []struct {
			Label string `json:"label"`
		} `json:"references"`
	}
	if json.Unmarshal(sourceRaw, &source) != nil || source.Kind != "session-reference" {
		return nil, false
	}
	if len(source.References) == 0 {
		return nil, true
	}
	var labels []string
	seen := map[string]bool{}
	for _, reference := range source.References {
		if reference.Label != "" && !seen[reference.Label] {
			seen[reference.Label] = true
			labels = append(labels, reference.Label)
		}
	}
	return labels, true
}

func parseSkillInvocationName(raw json.RawMessage) (string, bool) {
	var event struct {
		Data struct {
			Source  json.RawMessage `json:"source"`
			Message *struct {
				Source json.RawMessage `json:"source"`
			} `json:"message"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return "", false
	}
	sourceRaw := event.Data.Source
	if event.Data.Message != nil {
		sourceRaw = event.Data.Message.Source
	}
	var source struct{ Kind, Name string }
	if json.Unmarshal(sourceRaw, &source) != nil || source.Kind != "skill-invocation" || source.Name == "" {
		return "", false
	}
	return source.Name, true
}

func userMessageReferenceLabelsView(snap session.ViewState, seq float64) []string {
	if seq <= 0 {
		return nil
	}
	n := snap.MessageCount()
	for i := 0; i < n; i++ {
		message := snap.MessageAt(i)
		if message.Seq != seq+1 || message.Kind != session.MessageKindContext || !bytes.Contains(message.Raw, []byte("session-reference")) {
			continue
		}
		if labels, ok := parseSessionReferenceLabels(message.Raw); ok {
			return labels
		}
	}
	return nil
}

func userMessageSkillNamesView(snap session.ViewState, target session.Message) []string {
	if target.Seq <= 0 {
		return nil
	}
	n := snap.MessageCount()
	hasContext := false
	sorted := true
	var prevSeq float64
	for i := 0; i < n; i++ {
		message := snap.MessageAt(i)
		if i > 0 && message.Seq < prevSeq {
			sorted = false
		}
		prevSeq = message.Seq
		if !hasContext && message.Kind == session.MessageKindContext && bytes.Contains(message.Raw, []byte("skill-invocation")) {
			hasContext = true
		}
	}
	if !hasContext {
		return nil
	}
	var order []int
	if !sorted {
		order = make([]int, n)
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(i, j int) bool {
			return snap.MessageAt(order[i]).Seq < snap.MessageAt(order[j]).Seq
		})
	}
	var names []string
	var seen map[string]bool
	contains := false
	for pos := 0; pos < n; pos++ {
		idx := pos
		if order != nil {
			idx = order[pos]
		}
		message := snap.MessageAt(idx)
		if message.Kind == session.MessageKindContext {
			if !bytes.Contains(message.Raw, []byte("skill-invocation")) {
				continue
			}
			if name, ok := parseSkillInvocationName(message.Raw); ok && !seen[name] {
				if seen == nil {
					seen = map[string]bool{}
				}
				seen[name] = true
				names = append(names, name)
			}
			continue
		}
		if message.Role == "user" && message.Kind == session.MessageKindText {
			contains = contains || message.Seq == target.Seq
			continue
		}
		if contains {
			return names
		}
		names, seen = nil, nil
	}
	if contains {
		return names
	}
	return nil
}

func userMessageContextFacts(snap session.ViewState, target session.Message) (labels, skills []string) {
	if target.Seq <= 0 {
		return nil, nil
	}
	key := snap.DurableHistoryProjectionKey()
	if !key.Valid() {
		key = snap.HistoryProjectionKey()
	}
	if !key.Valid() {
		return userMessageReferenceLabelsView(snap, target.Seq), userMessageSkillNamesView(snap, target)
	}
	userMessageContextMemo.Lock()
	if userMessageContextMemo.key == key {
		labels = userMessageContextMemo.refs[target.Seq]
		skills = userMessageContextMemo.skills[target.Seq]
		userMessageContextMemo.Unlock()
		return labels, skills
	}
	userMessageContextMemo.Unlock()

	var refsMap map[float64][]string
	var refSeen map[float64]bool
	var skillsMap map[float64][]string
	hasSkillContext := false
	sorted := true
	var prevSeq float64
	n := snap.MessageCount()
	for i := 0; i < n; i++ {
		msg := snap.MessageAt(i)
		if i > 0 && msg.Seq < prevSeq {
			sorted = false
		}
		prevSeq = msg.Seq
		if msg.Kind != session.MessageKindContext {
			continue
		}
		if msg.Seq > 1 && bytes.Contains(msg.Raw, []byte("session-reference")) && !refSeen[msg.Seq-1] {
			if parsed, ok := parseSessionReferenceLabels(msg.Raw); ok {
				if refSeen == nil {
					refSeen = map[float64]bool{}
				}
				refSeen[msg.Seq-1] = true
				if len(parsed) > 0 {
					if refsMap == nil {
						refsMap = map[float64][]string{}
					}
					refsMap[msg.Seq-1] = parsed
				}
			}
		}
		if !hasSkillContext && bytes.Contains(msg.Raw, []byte("skill-invocation")) {
			hasSkillContext = true
		}
	}
	if hasSkillContext {
		var order []int
		if !sorted {
			order = make([]int, n)
			for i := range order {
				order[i] = i
			}
			sort.SliceStable(order, func(i, j int) bool {
				return snap.MessageAt(order[i]).Seq < snap.MessageAt(order[j]).Seq
			})
		}
		var names []string
		var seen map[string]bool
		var batchUserSeqs []float64
		userSeqSeen := map[float64]bool{}
		flushBatch := func() {
			if len(names) > 0 && len(batchUserSeqs) > 0 {
				if skillsMap == nil {
					skillsMap = map[float64][]string{}
				}
				for _, seq := range batchUserSeqs {
					skillsMap[seq] = names
				}
			}
			names = nil
			seen = nil
			batchUserSeqs = batchUserSeqs[:0]
		}
		for pos := 0; pos < n; pos++ {
			idx := pos
			if order != nil {
				idx = order[pos]
			}
			msg := snap.MessageAt(idx)
			if msg.Kind == session.MessageKindContext {
				if !bytes.Contains(msg.Raw, []byte("skill-invocation")) {
					continue
				}
				if name, ok := parseSkillInvocationName(msg.Raw); ok && !seen[name] {
					if seen == nil {
						seen = map[string]bool{}
					}
					seen[name] = true
					names = append(names, name)
				}
				continue
			}
			if msg.Role == "user" && msg.Kind == session.MessageKindText {
				if msg.Seq > 0 && !userSeqSeen[msg.Seq] {
					userSeqSeen[msg.Seq] = true
					batchUserSeqs = append(batchUserSeqs, msg.Seq)
				}
				continue
			}
			flushBatch()
		}
		flushBatch()
	}
	userMessageContextMemo.Lock()
	userMessageContextMemo.key = key
	userMessageContextMemo.refs = refsMap
	userMessageContextMemo.skills = skillsMap
	userMessageContextMemo.Unlock()
	return refsMap[target.Seq], skillsMap[target.Seq]
}

// Only direct messages and sourced contexts share a skill batch. Any other
// visible transcript contribution closes it, including the durable turn tail.
func userMessageSkillNames(messages []session.Message, target session.Message) []string {
	if target.Seq <= 0 {
		return nil
	}
	hasContext := false
	for _, message := range messages {
		if message.Kind == session.MessageKindContext && bytes.Contains(message.Raw, []byte("skill-invocation")) {
			hasContext = true
			break
		}
	}
	if !hasContext {
		return nil
	}
	ordered := append([]session.Message(nil), messages...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Seq < ordered[j].Seq })
	var names []string
	seen, contains := map[string]bool{}, false
	for _, message := range ordered {
		if message.Kind == session.MessageKindContext {
			if !bytes.Contains(message.Raw, []byte("skill-invocation")) {
				continue
			}
			if name, ok := parseSkillInvocationName(message.Raw); ok && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
			continue
		}
		if message.Role == "user" && message.Kind == session.MessageKindText {
			contains = contains || message.Seq == target.Seq
			continue
		}
		if contains {
			return names
		}
		names, seen = nil, map[string]bool{}
	}
	if contains {
		return names
	}
	return nil
}

// Recall labels belong only to the direct user event immediately preceding
// their sourced context event. Neither current titles nor a matching substring
// elsewhere in history establishes that relationship.
func userMessageReferenceLabels(messages []session.Message, seq float64) []string {
	if seq <= 0 {
		return nil
	}
	for _, message := range messages {
		if message.Seq != seq+1 || message.Kind != session.MessageKindContext || !bytes.Contains(message.Raw, []byte("session-reference")) {
			continue
		}
		if labels, ok := parseSessionReferenceLabels(message.Raw); ok {
			return labels
		}
	}
	return nil
}
