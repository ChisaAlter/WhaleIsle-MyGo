//go:build linux

package text

import "unicode/utf8"

// utf8Text encodes runes as UTF-8, with the rune index of every byte and
// of the end.
func utf8Text(runes []rune) (text []byte, index []int) {
	text = make([]byte, 0, len(runes)+1)
	index = make([]int, 0, len(runes)+1)
	for i, r := range runes {
		n := len(text)
		text = utf8.AppendRune(text, r)
		for range len(text) - n {
			index = append(index, i)
		}
	}
	index = append(index, len(runes))
	return text, index
}
