package shortcuts

import "errors"

// ErrorKind classifies the latest Editor failure so UI surfaces do not rely on
// string prefix matching to separate keybinding conflicts from storage faults.
type ErrorKind uint8

const (
	ErrorNone ErrorKind = iota
	ErrorValidation
	ErrorConflict
	ErrorPersistence
)

// ConflictError reports a shortcut binding conflict or policy issue returned by
// validation or shared preference persistence.
type ConflictError struct {
	Issue     string
	Conflicts []string
	Message   string
}

func (e *ConflictError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Issue != "" {
		return e.Issue
	}
	return "shortcut conflict"
}

// IsConflictError reports whether err carries a typed ConflictError.
func IsConflictError(err error) bool {
	var ce *ConflictError
	return errors.As(err, &ce)
}
