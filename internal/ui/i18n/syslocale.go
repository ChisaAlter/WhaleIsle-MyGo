package i18n

import "whaleisle/internal/syslocale"

// SystemLocale reports the language the host session is set to, so dialogs
// shown before config.json (and therefore the stored locale) can be read still
// speak one language. Only the two catalog languages exist, so any non-Chinese
// setting reads English.
func SystemLocale() string {
	if syslocale.IsChinese() {
		return LocaleZH
	}
	return LocaleEN
}
