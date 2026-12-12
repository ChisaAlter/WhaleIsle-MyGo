// Package designguard holds the ratchet that keeps hard-coded colors and
// radius/spacing literals from growing in internal/ui (including
// internal/ui/coss, excluding internal/ui/design, internal/ui/designguard, and
// testdata) and non-test cmd/whaleisle files that import
// github.com/egoist/mygo/ui. The baseline in testdata/baseline.json records
// today's counts per repo-relative file path; a count may only shrink, and any
// reduction must be locked by regenerating the baseline with
//
//	DESIGNGUARD_UPDATE=1 go test ./internal/ui/designguard
package designguard
