package design

import "github.com/egoist/mygo/ui"

// ProjectWarningInk is the warm amber accent used by project sidebar activity
// indicators when a project is blocked, paused or awaiting review.
var ProjectWarningInk = ui.RGB(221, 134, 41)

// ProjectSecondaryInk returns the secondary label ink used by project revert
// confirmation dialogs in light and dark schemes.
func ProjectSecondaryInk(dark bool) ui.Color {
	if dark {
		return ui.RGB(207, 211, 214)
	}
	return ui.RGB(97, 102, 107)
}

// ProjectDiffTokens holds the recorded-patch panel, divider and add/remove inks
// for project requirement change diffs.
type ProjectDiffTokens struct {
	Panel    ui.Color
	BorderL1 ui.Color
	Added    ui.Color
	Removed  ui.Color
}

// ProjectDiffColors returns the recorded-patch palette for light or dark schemes.
func ProjectDiffColors(dark bool) ProjectDiffTokens {
	if dark {
		return ProjectDiffTokens{
			Panel:    ui.RGB(44, 44, 46),
			BorderL1: InlineCodeBorder(true),
			Added:    ui.RGB(34, 197, 94),
			Removed:  ui.RGB(242, 90, 90),
		}
	}
	return ProjectDiffTokens{
		Panel:    TW.White,
		BorderL1: InlineCodeBorder(false),
		Added:    ui.RGB(34, 197, 94),
		Removed:  ui.RGB(236, 19, 19),
	}
}

// BotAvatarEyeInk and BotAvatarEyeFill are the pupil/outline and sclera fills
// of the generated bot blob avatar.
var (
	BotAvatarEyeInk  = ui.RGB(15, 17, 21)
	BotAvatarEyeFill = TW.White
)

// BotAvatarColor resolves a named preset swatch for bot blob avatars.
func BotAvatarColor(name string, fg, muted ui.Color) ui.Color {
	black, white := BotAvatarEyeInk, BotAvatarEyeFill
	blue, red, green := ui.RGB(65, 118, 230), ui.RGB(239, 68, 68), ui.RGB(34, 197, 94)
	switch name {
	case "ink":
		return fg
	case "brown":
		return ui.RGB(221, 134, 41).Mix(black, .3)
	case "red":
		return red
	case "orange":
		return ui.RGB(245, 158, 11)
	case "yellow":
		return ui.RGB(247, 173, 49)
	case "green":
		return green
	case "teal":
		return green.Mix(blue, .45)
	case "blue":
		return blue
	case "purple":
		return red.Mix(ui.RGB(72, 104, 178), .6)
	case "pink":
		return ui.RGB(242, 90, 90).Mix(white, .3)
	default:
		return muted
	}
}
