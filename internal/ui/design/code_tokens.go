package design

import "github.com/egoist/mygo/ui"

// TerminalANSIPalette is Ghostty's built-in default sixteen-color ANSI palette
// shared across light and dark schemes so terminal output colors remain stable
// when the window scheme switches.
var TerminalANSIPalette = [16]ui.Color{
	ui.Hex("#1d1f21"), ui.Hex("#cc6566"), ui.Hex("#b6bd68"), ui.Hex("#f0c674"),
	ui.Hex("#82a2be"), ui.Hex("#b294bb"), ui.Hex("#8abeb7"), ui.Hex("#c4c8c6"),
	ui.Hex("#666666"), ui.Hex("#d54e53"), ui.Hex("#b9ca4b"), ui.Hex("#e7c547"),
	ui.Hex("#7aa6da"), ui.Hex("#c397d8"), ui.Hex("#70c0b1"), ui.Hex("#eaeaea"),
}

// TerminalCursor returns the terminal block cursor color for the active scheme.
func TerminalCursor(dark bool) ui.Color {
	if dark {
		return ui.RGB(180, 203, 255)
	}
	return ui.RGB(38, 56, 78)
}

// TerminalSelection returns the terminal text selection fill for the active scheme.
func TerminalSelection(dark bool) ui.Color {
	if dark {
		return ui.RGBA(180, 203, 255, .25)
	}
	return ui.RGBA(37, 63, 99, .2)
}

// TerminalSearchMatch returns the secondary highlight fill for visible terminal
// search matches, visually distinct from TerminalSelection.
func TerminalSearchMatch(dark bool) ui.Color {
	if dark {
		return ui.RGBA(245, 194, 17, 0.28)
	}
	return ui.RGBA(245, 180, 0, 0.28)
}

// TerminalSearchActiveMatch returns the high-contrast primary highlight fill
// for the active terminal search match.
func TerminalSearchActiveMatch(dark bool) ui.Color {
	if dark {
		return ui.RGBA(255, 152, 0, 0.62)
	}
	return ui.RGBA(245, 130, 0, 0.55)
}

// SyntaxPalette holds the fixed Shiki syntax highlighting tokens shared by
// code blocks and tool code viewers.
type SyntaxPalette struct {
	Constant   ui.Color
	Str        ui.Color
	Comment    ui.Color
	Keyword    ui.Color
	Param      ui.Color
	Function   ui.Color
	StringExpr ui.Color
	Punct      ui.Color
	Link       ui.Color
}

var (
	syntaxLight = SyntaxPalette{
		Constant:   ui.Hex("#1c7ed6"),
		Str:        ui.Hex("#2f9e44"),
		Comment:    ui.Hex("#868e96"),
		Keyword:    ui.Hex("#d6336c"),
		Param:      ui.Hex("#e8590c"),
		Function:   ui.Hex("#6741d9"),
		StringExpr: ui.Hex("#2b8a3e"),
		Punct:      ui.Hex("#495057"),
		Link:       ui.Hex("#1971c2"),
	}
	syntaxDark = SyntaxPalette{
		Constant:   ui.Hex("#4dabf7"),
		Str:        ui.Hex("#69db7c"),
		Comment:    ui.Hex("#adb5bd"),
		Keyword:    ui.Hex("#faa2c1"),
		Param:      ui.Hex("#ffa94d"),
		Function:   ui.Hex("#b197fc"),
		StringExpr: ui.Hex("#8ce99a"),
		Punct:      ui.Hex("#ced4da"),
		Link:       ui.Hex("#74c0fc"),
	}
)

// SyntaxColors returns the Shiki syntax palette for light or dark surfaces.
func SyntaxColors(dark bool) SyntaxPalette {
	if dark {
		return syntaxDark
	}
	return syntaxLight
}

// InlineCodeFill returns the fallback translucent chip fill for inline code
// when the active skin does not override --dsw-alias-markdown-inline-code.
func InlineCodeFill(dark bool) ui.Color {
	if dark {
		return ui.RGBA(255, 255, 255, 0.08)
	}
	return ui.RGBA(38, 49, 72, 0.06)
}

// InlineCodeBorder returns the fallback hairline border color for inline code
// when the active skin does not override --dsw-alias-border-l1.
func InlineCodeBorder(dark bool) ui.Color {
	if dark {
		return ui.RGBA(255, 255, 255, 0.06)
	}
	return ui.RGBA(0, 0, 0, 0.04)
}

// MarkdownLink returns the default link accent color when a markdown surface
// does not supply an explicit theme accent.
func MarkdownLink(dark bool) ui.Color {
	if dark {
		return ui.Hex("#6ea8ff")
	}
	return ui.Hex("#4176e6")
}
