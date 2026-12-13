// Package projects draws the native Project entry beside workspace sessions.
package projects

import (
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

type Model = session.ProjectModel

func presentationOf(m Model) *projectPresentation {
	p, _ := m.Presentation.(*projectPresentation)
	return p
}

func tr(zh, en string) string {
	return i18n.Pick(zh, en)
}
