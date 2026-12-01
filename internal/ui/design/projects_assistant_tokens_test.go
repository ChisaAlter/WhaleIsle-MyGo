package design

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestProjectsAndAssistantTokens(t *testing.T) {
	if ProjectWarningInk != ui.RGB(221, 134, 41) {
		t.Fatalf("ProjectWarningInk = %v", ProjectWarningInk)
	}
	if ProjectSecondaryInk(false) != ui.RGB(97, 102, 107) || ProjectSecondaryInk(true) != ui.RGB(207, 211, 214) {
		t.Fatalf("ProjectSecondaryInk mismatch: light=%v dark=%v", ProjectSecondaryInk(false), ProjectSecondaryInk(true))
	}
	lightDiff, darkDiff := ProjectDiffColors(false), ProjectDiffColors(true)
	if lightDiff.Panel != TW.White || lightDiff.BorderL1 != ui.RGBA(0, 0, 0, .04) || lightDiff.Added != ui.RGB(34, 197, 94) || lightDiff.Removed != ui.RGB(236, 19, 19) {
		t.Fatalf("light ProjectDiffColors = %+v", lightDiff)
	}
	if darkDiff.Panel != ui.RGB(44, 44, 46) || darkDiff.BorderL1 != ui.RGBA(255, 255, 255, .06) || darkDiff.Added != ui.RGB(34, 197, 94) || darkDiff.Removed != ui.RGB(242, 90, 90) {
		t.Fatalf("dark ProjectDiffColors = %+v", darkDiff)
	}
	fg, muted := ui.RGB(1, 2, 3), ui.RGB(4, 5, 6)
	if BotAvatarColor("ink", fg, muted) != fg || BotAvatarColor("unknown", fg, muted) != muted {
		t.Fatalf("BotAvatarColor fallback mismatch")
	}
	if BotAvatarColor("blue", fg, muted) != ui.RGB(65, 118, 230) || BotAvatarColor("red", fg, muted) != ui.RGB(239, 68, 68) || BotAvatarColor("green", fg, muted) != ui.RGB(34, 197, 94) {
		t.Fatalf("BotAvatarColor primary swatch mismatch")
	}
	if BotAvatarEyeInk != ui.RGB(15, 17, 21) || BotAvatarEyeFill != TW.White {
		t.Fatalf("BotAvatar eye tokens mismatch: %v %v", BotAvatarEyeInk, BotAvatarEyeFill)
	}
}
