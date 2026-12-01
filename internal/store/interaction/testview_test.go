package interaction

// testView is the pre-publication Snapshot shape the package tests assert
// on: the published view plus the live question cards.
func (s *Store) testView() ViewState {
	v := s.Snapshot().Value
	v.QuestionCards = s.QuestionCards()
	return v
}

func (s *Store) testQuestionRow(eventID, questionID string) QuestionRowView {
	for _, row := range s.QuestionCards()[eventID].Rows {
		if row.ID == questionID {
			return row
		}
	}
	return QuestionRowView{}
}

func (s *Store) testQuestionSingleSelect(eventID, questionID string) string {
	row := s.testQuestionRow(eventID, questionID)
	if len(row.Selected) == 0 {
		return ""
	}
	return row.Selected[0]
}
