package interaction

import (
	"regexp"
	"strings"
	"time"
)

// QuestionRowView is one question line in the interaction card.
type QuestionRowView struct {
	Selected           []string
	Custom             string
	ID                 string
	Question           string
	Detail             string
	OptionDescriptions []string
	Header             string
	OptionLabels       []string
	// Recommended mirrors OptionLabels: an option whose label carries the
	// Host's "(recommended)" suffix. The suffix stays in the label so answers
	// round-trip unchanged; the UI shows the badge instead of the words.
	Recommended []bool
	MultiSelect bool
	Skipped     bool
}

// QuestionCardView is parsed user-questions/request payload for UI.
type QuestionCardView struct {
	Index              int
	Wait               *QuestionWaitView
	Hidden             bool
	PlanReview         *PlanReview
	PlanReviewHidden   bool
	PlanReviewCanRetry bool
	EventID            string
	Rows               []QuestionRowView
}

type draftSession struct {
	index            int
	wait             questionWaitState
	hidden           bool
	planReviewHidden bool
	req              userQuestionsRequest
	planReview       *PlanReview
	staticRows       []QuestionRowView
	answers          map[string]*answerDraft
}

type answerDraft struct {
	skipped  bool
	selected []string
	custom   string
}

// Matches QuestionComposer.parseRecommendedLabel's suffix and ECMAScript whitespace.
// Keep the complete label in the draft and wire answer; this is not confirmation.
var recommendedQuestionSuffix = regexp.MustCompile(`(?i)(?:\((?:recommended|推荐)\)|（(?:recommended|推荐)）)[\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]*$`)

func buildStaticQuestionRows(questions []userQuestionItem) []QuestionRowView {
	if len(questions) == 0 {
		return nil
	}
	rows := make([]QuestionRowView, 0, len(questions))
	for _, q := range questions {
		row := QuestionRowView{
			ID:          q.ID,
			Question:    q.Question,
			Header:      q.Header,
			Detail:      q.Detail,
			MultiSelect: q.MultiSelect,
		}
		if len(q.Options) > 0 {
			row.OptionLabels = make([]string, len(q.Options))
			row.OptionDescriptions = make([]string, len(q.Options))
			row.Recommended = make([]bool, len(q.Options))
			for i, o := range q.Options {
				row.OptionLabels[i] = o.Label
				row.OptionDescriptions[i] = o.Description
				row.Recommended[i] = recommendedQuestionSuffix.MatchString(o.Label)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func newDraftSession(req userQuestionsRequest) *draftSession {
	planReview := planReviewOf(req.Questions)
	staticRows := buildStaticQuestionRows(req.Questions)
	ds := &draftSession{
		req:        req,
		planReview: planReview,
		staticRows: staticRows,
		answers:    make(map[string]*answerDraft, len(req.Questions)),
	}
	for i, q := range req.Questions {
		ad := &answerDraft{}
		if len(q.Options) > 0 && planReview == nil && staticRows[i].Recommended[0] {
			label := q.Options[0].Label
			ad.selected = []string{label}
		}
		ds.answers[q.ID] = ad
	}
	return ds
}

func (ds *draftSession) resolvedPlanReview() *PlanReview {
	if ds.planReview != nil || len(ds.staticRows) == len(ds.req.Questions) {
		return ds.planReview
	}
	ds.planReview = planReviewOf(ds.req.Questions)
	return ds.planReview
}

// RecommendedQuestionLabel returns the option label without the Host's
// "(recommended)" suffix, for display only; drafts and wire answers keep the
// complete label.
func RecommendedQuestionLabel(label string) string {
	if loc := recommendedQuestionSuffix.FindStringIndex(label); loc != nil {
		if trimmed := strings.TrimSpace(label[:loc[0]]); trimmed != "" {
			return trimmed
		}
	}
	return label
}

func (ds *draftSession) cardView(eventID string) QuestionCardView {
	cv, _ := ds.cardViewAt(eventID, time.Now())
	return cv
}

func (ds *draftSession) cardViewAt(eventID string, now time.Time) (QuestionCardView, bool) {
	if len(ds.staticRows) != len(ds.req.Questions) {
		ds.staticRows = buildStaticQuestionRows(ds.req.Questions)
		ds.planReview = planReviewOf(ds.req.Questions)
	}
	runningWait := ds.wait.active && !ds.wait.deadline.IsZero()
	cv := QuestionCardView{
		Index:            min(max(ds.index, 0), max(0, len(ds.req.Questions)-1)),
		Wait:             ds.wait.view(now),
		Hidden:           ds.hidden,
		EventID:          eventID,
		PlanReview:       ds.planReview,
		PlanReviewHidden: ds.planReviewHidden,
	}
	if len(ds.staticRows) > 0 {
		rows := make([]QuestionRowView, len(ds.staticRows))
		for i, staticRow := range ds.staticRows {
			row := staticRow
			if ad := ds.answers[staticRow.ID]; ad != nil {
				row.Skipped = ad.skipped
				if len(ad.selected) > 0 {
					row.Selected = append([]string(nil), ad.selected...)
				}
				row.Custom = ad.custom
			}
			rows[i] = row
		}
		cv.Rows = rows
	}
	return cv, runningWait
}

func (ds *draftSession) buildAnswer() userQuestionsAnswer {
	var answers []userQuestionsAnswerItem
	for _, q := range ds.req.Questions {
		ad := ds.answers[q.ID]
		if ad == nil {
			continue
		}
		item := userQuestionsAnswerItem{ID: q.ID, Selected: []string{}}
		if ad.skipped {
			answers = append(answers, item)
			continue
		}
		if len(q.Options) > 0 {
			item.Selected = append([]string{}, ad.selected...)
		}
		if strings.TrimSpace(ad.custom) != "" {
			c := strings.TrimSpace(ad.custom)
			item.Custom = &c
		}
		answers = append(answers, item)
	}
	return userQuestionsAnswer{Answers: answers}
}

func (ds *draftSession) answerValid() bool {
	for _, q := range ds.req.Questions {
		ad := ds.answers[q.ID]
		if ad == nil {
			return false
		}
		if ad.skipped {
			continue
		}
		if len(q.Options) > 0 {
			if len(ad.selected) == 0 && strings.TrimSpace(ad.custom) == "" {
				return false
			}
			continue
		}
		if strings.TrimSpace(ad.custom) == "" {
			return false
		}
	}
	return len(ds.req.Questions) > 0
}

func containsLabel(labels []string, label string) bool {
	for _, l := range labels {
		if l == label {
			return true
		}
	}
	return false
}

func appendUnique(labels []string, label string) []string {
	if containsLabel(labels, label) {
		return labels
	}
	return append(labels, label)
}

func removeLabel(labels []string, label string) []string {
	out := labels[:0]
	for _, l := range labels {
		if l != label {
			out = append(out, l)
		}
	}
	return out
}

// SetQuestionSkipped explicitly completes one generic question without an answer.
// Undoing a skip leaves it unanswered; selecting or typing an answer also clears it.
func (s *Store) SetQuestionSkipped(eventID, questionID string, skipped bool) {
	defer s.persistQuestionDrafts()
	s.mu.Lock()
	p, ds := s.findPending(eventID), s.questionDrafts[eventID]
	if p == nil || p.Event != EventUserQuestions || p.Sending || ds == nil || planReviewOf(ds.req.Questions) != nil {
		s.unlockPublish()
		return
	}
	ad := ds.answers[questionID]
	if ad == nil {
		s.unlockPublish()
		return
	}
	s.setQuestionSkippedDraftLocked(eventID, ad, skipped)
	s.unlockPublish()
	s.fire()
}

func (s *Store) setQuestionSkippedDraftLocked(eventID string, ad *answerDraft, skipped bool) {
	s.engageQuestionLocked(eventID)
	ad.skipped = skipped
	if skipped {
		ad.selected = nil
		ad.custom = ""
	}
	s.bumpDraftRevLocked()
}
