package theme

import "whaleisle/internal/renderpolicy"

func SerializeFamily(f Family) string {
	return renderpolicy.SerializeThemeFamily(f)
}
