//go:build darwin

package text

import (
	"unicode/utf16"
	"unicode/utf8"
)

// appendUTF16 appends the UTF-16 encoding of runes to text, and the rune
// index of every code unit and of the end to index.
func appendUTF16(text []uint16, index []int, runes []rune) ([]uint16, []int) {
	for i, r := range runes {
		if r >= 0x10000 && r <= utf8.MaxRune {
			a, b := utf16.EncodeRune(r)
			text = append(text, uint16(a), uint16(b))
			index = append(index, i, i)
			continue
		}
		if r > 0xFFFF || (r >= 0xD800 && r < 0xE000) {
			r = utf8.RuneError
		}
		text = append(text, uint16(r))
		index = append(index, i)
	}
	index = append(index, len(runes))
	return text, index
}
