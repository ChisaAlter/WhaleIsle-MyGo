// Package storelocale localizes copy that originates below the UI layer: store
// error and status text plus desktop runtime messages that end up in banners,
// rows and toasts.
//
// The active locale already lives in internal/ui/i18n (set from config at start
// up and when the user switches language). This package only registers its keys
// into that catalog and resolves them through it, so store and desktop copy
// cannot drift from the UI language and there is no second locale state to
// synchronise. It deliberately keeps no catalog of its own.
package storelocale

import (
	"fmt"

	ui18n "whaleisle/internal/ui/i18n"
)

// AuthoredError carries curated, view-ready validation copy through an error
// return so state.FaultOf can preserve it verbatim instead of collapsing it to
// an unknown generic sentence. Never construct it from raw error text.
type AuthoredError struct {
	msg string
}

func (e AuthoredError) Error() string        { return e.msg }
func (e AuthoredError) AuthoredCopy() string { return e.msg }

// Error builds an AuthoredError from a registered storelocale catalog key.
func Error(key string) error { return AuthoredError{msg: T(key)} }

// Errorf formats a registered storelocale catalog key as an AuthoredError.
func Errorf(key string, args ...any) error { return AuthoredError{msg: fmt.Sprintf(T(key), args...)} }

// Authored wraps curated static validation copy as an AuthoredError.
func Authored(text string) error { return AuthoredError{msg: text} }

// T resolves key through the shared catalog (zh-CN, then English, then key).
func T(key string) string { return ui18n.T(key) }

// Locale reports the active catalog id, for the rare message that has to branch
// on the language instead of using a full sentence per locale.
func Locale() string { return ui18n.Locale() }

// HTMLLang maps a locale id or bare language tag onto an allowlisted BCP 47
// HTML lang attribute value ("zh-CN" or "en").
func HTMLLang(locale string) string { return ui18n.HTMLLang(locale) }

// Pick returns the Chinese string when the active catalog speaks Chinese and the
// English one otherwise, for copy this layer chooses per language.
func Pick(zh, en string) string { return ui18n.Pick(zh, en) }

// register adds one key to the shared catalog. Generated key files call it from
// init; registration is init-only for the same reason i18n.Register is.
func register(key, zh, en string) { ui18n.Register(key, zh, en) }
