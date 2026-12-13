package interaction

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

type questionEditorFlow struct {
	focusID, feedback  string
	minimized, summary bool
}
type questionEditorKeys struct{ composing, compositionEnded bool }

// Native TextArea routes marked-text events directly to its text adapter, not
// HandleInput. Observe its state during builds; an Element cannot be queried
// from the later input callback because build-pass handles have expired.
func (k *questionEditorKeys) observeComposition(composing bool) {
	if k.composing && !composing {
		k.compositionEnded = true
	}
	k.composing = composing
}

// This hook is attached only to the custom answer field. Shift+Enter stays a
// native newline; input-method composition and its committing Enter cannot
// advance or submit the request. It never installs a page/window shortcut.
func (k *questionEditorKeys) handle(ev ui.InputEvent, composing bool, advance func()) bool {
	switch ev.Kind {
	case ui.InputCompose:
		k.composing = ev.Text != ""
		k.compositionEnded = !k.composing
		return false
	case ui.InputText:
		if k.composing {
			k.composing = false
			k.compositionEnded = true
		}
		return false
	case ui.InputKeyUp:
		k.compositionEnded = false
		return false
	}
	if ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyEnter {
		return false
	}
	if composing || k.composing || k.compositionEnded {
		return true
	}
	if ev.Mods&ui.Shift != 0 {
		return false
	}
	if !ev.Repeat {
		advance()
	}
	return true
}

func questionAnswerBody(c *ui.Context, p interaction.Pending, row interaction.QuestionRowView, rowIndex int, store CardStore, flow *questionEditorFlow, fg, muted ui.Color) bool {
	area := ui.Scroll(c.Key("question-answer:"+p.AgentID+":"+p.EventID+":"+strconv.Itoa(rowIndex))).
		Label(i18n.Pick("问题内容", "Question content")).FillWidth().MinWidth(0).Shrink(1).MinHeight(0).Padding(design.Sp(1), design.Sp(3)).Gap(design.Sp(0.25)).Disabled(p.Sending)
	area.Children(func() {
		label := row.Question
		if label == "" {
			label = row.Header
		}
		questionDetail(c, row.Detail, fg, muted)
		for index, opt := range row.OptionLabels {
			checked := slices.Contains(row.Selected, opt)
			description := ""
			if index < len(row.OptionDescriptions) {
				description = row.OptionDescriptions[index]
			}
			option := opt
			toggle := func() {
				next := !checked
				if !row.MultiSelect {
					next = true
				}
				store.SetQuestionOptionChecked(p.EventID, row.ID, option, next)
				if !row.MultiSelect {
					store.AdvanceQuestionChoice(p.AgentID, p.EventID, row.ID)
				}
				flow.feedback = ""
			}
			recommended := index < len(row.Recommended) && row.Recommended[index]
			display := interaction.RecommendedQuestionLabel(opt)
			choice := questionOptionCard(c, "question-option:"+row.ID+":"+strconv.Itoa(index), index, display, description, checked, row.MultiSelect, p.Sending, recommended, toggle)
			// Enter keeps the wizard's meaning (validate and advance); Space is
			// the toggle, as a native radio/check-box pair behaves.
			choice.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown || ev.Repeat {
					return false
				}
				switch ev.Key {
				case ui.KeyEnter:
					flow.focusID, flow.feedback = store.SubmitQuestionBatch(p.AgentID, p.EventID)
					return true
				case ui.KeySpace:
					toggle()
					return true
				}
				return false
			})
		}
		// Frame-local binding prevents pre-Sending events from mutating the draft.
		custom := row.Custom
		input := coss.Textarea(c, &custom, coss.TextareaOptions{
			Key:         "question-custom",
			Label:       i18n.Pick("问题回答：", "Question answer: ") + label,
			Placeholder: i18n.T(i18n.KeyChatQuestionCustomPlaceholder),
			MaxLines:    5,
		}).Lines(1, 5).MinHeight(41)
		keys := ui.Local(input, "question-enter", func() questionEditorKeys { return questionEditorKeys{} })
		input.OnChange(func() { store.SetQuestionCustom(p.EventID, row.ID, custom); flow.feedback = "" })
		composing := input.Composing()
		keys.observeComposition(composing)
		input.HandleInput(func(ev ui.InputEvent) bool {
			return keys.handle(ev, composing, func() { flow.focusID, flow.feedback = store.ContinueQuestion(p.AgentID, p.EventID, row.ID) })
		})
		if flow.focusID == row.ID && !p.Sending {
			input.Focus()
			flow.focusID = ""
		}
	})
	return area.FocusWithin()
}
