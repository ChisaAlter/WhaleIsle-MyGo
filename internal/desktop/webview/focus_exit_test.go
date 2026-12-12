package webview

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestIsAddressFocusShortcut(t *testing.T) {
	key := func(k string, ctrl, shift, alt, meta, down bool) mygo.KeyInput {
		return mygo.KeyInput{Key: k, Control: ctrl, Shift: shift, Alt: alt, Meta: meta, Down: down}
	}
	cases := []struct {
		name string
		in   mygo.KeyInput
		want bool
	}{
		{"ctrl+l", key("l", true, false, false, false, true), true},
		{"cmd+l", key("l", false, false, false, true, true), true},
		{"alt+d", key("d", false, false, true, false, true), true},
		{"ctrl+l key up", key("l", true, false, false, false, false), false},
		{"ctrl+shift+l", key("l", true, true, false, false, true), false},
		{"ctrl+alt+l", key("l", true, false, true, false, true), false},
		{"ctrl+alt+d", key("d", true, false, true, false, true), false},
		{"plain l", key("l", false, false, false, false, true), false},
		{"ctrl+shift+i is devtools not address", key("i", true, true, false, false, true), false},
	}
	for _, tc := range cases {
		if got := IsAddressFocusShortcut(tc.in); got != tc.want {
			t.Errorf("%s: IsAddressFocusShortcut = %v, want %v", tc.name, got, tc.want)
		}
	}
}
