package shortcuts

import "errors"

func functionKey(key string) bool {
	switch key {
	case "F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12":
		return true
	}
	return false
}

func (e *Editor) BeginRecording(id string) {
	if e.ReadError != "" || e.ResetPending || e.drafts[id] == nil {
		return
	}
	e.Recording = id
	e.ClearError()
	e.Status = ""
}
func (e *Editor) CancelRecording() { e.Recording = "" }

// SaveRow follows the original inline editor: a released recording, clear or
// reset submits only that command against the revision the editor reviewed.
// Other native text drafts remain uncommitted and survive a failed write.
func (e *Editor) SaveRow(id string, reset bool) bool {
	ok, _ := e.saveRow(id, reset)
	return ok
}

func (e *Editor) saveRow(id string, reset bool) (saved bool, persistFailed bool) {
	if e.drafts[id] == nil || e.ReadError != "" || e.persist == nil {
		return false, false
	}
	value := *e.drafts[id]
	isReset := reset || e.resetDrafts[id]
	issue := ""
	if isReset {
		if e.describeReset != nil {
			issue = e.describeReset(id)
		} else if !e.shared {
			issue = Validate(e.Values())[id]
		}
	} else {
		if e.describe != nil {
			issue = e.describe(id, value)
		} else if !e.shared {
			issue = Validate(e.Values())[id]
		}
	}
	if issue != "" {
		if isReset {
			*e.drafts[id] = e.active[id]
			delete(e.resetDrafts, id)
			e.setError(ErrorConflict, issue, &ConflictError{Message: issue})
		} else {
			e.setError(ErrorValidation, issue, nil)
		}
		return false, false
	}
	chord, err := Parse(value)
	if err != nil {
		if isReset {
			*e.drafts[id] = e.active[id]
			delete(e.resetDrafts, id)
		}
		e.setError(ErrorValidation, err.Error(), err)
		return false, false
	}
	value = chord.String()
	patch := value
	if isReset && e.shared {
		patch = "\x00reset"
	}
	if err = e.persist(map[string]string{id: patch}); err != nil {
		var conflictErr *ConflictError
		if errors.As(err, &conflictErr) {
			if isReset {
				*e.drafts[id] = e.active[id]
				delete(e.resetDrafts, id)
			}
			e.setError(ErrorConflict, conflictErr.Error(), err)
			return false, false
		}
		e.setError(ErrorPersistence, "Save failed; draft retained: "+err.Error(), err)
		return false, true
	}
	e.active[id], *e.drafts[id] = value, value
	delete(e.resetDrafts, id)
	e.Recording = ""
	e.ClearError()
	e.Status = "Saved"
	return true, false
}
func (e *Editor) RecordAndSave(raw string) bool {
	id := e.Recording
	if id == "" || e.drafts[id] == nil {
		return false
	}
	chord, err := Parse(raw)
	if err != nil || chord.Key == "" {
		e.setError(ErrorValidation, "Unsupported physical shortcut", err)
		return false
	}
	prev := *e.drafts[id]
	delete(e.resetDrafts, id)
	*e.drafts[id] = chord.String()
	ok, persistFailed := e.saveRow(id, false)
	if !ok && !persistFailed {
		*e.drafts[id] = prev
	}
	return ok
}
func (e *Editor) Record(raw string) bool {
	if e.Recording == "" || e.drafts[e.Recording] == nil {
		return false
	}
	chord, err := Parse(raw)
	if err != nil || chord.Key == "" {
		e.setError(ErrorValidation, "请按有效组合键；Escape 取消 / Press a valid chord; Escape cancels", err)
		return false
	}
	*e.drafts[e.Recording] = chord.String()
	e.Recording = ""
	e.ClearError()
	e.Status = "已录入草稿；保存后生效 / Recorded as draft; save to apply"
	return true
}
