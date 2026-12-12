package i18n

import "testing"

func TestHTMLLangAllowlist(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "zh", want: LocaleZH},
		{in: "zh-CN", want: LocaleZH},
		{in: "zh_CN", want: LocaleZH},
		{in: "zh-Hant-TW", want: LocaleZH},
		{in: " ZH-cn ", want: LocaleZH},
		{in: "en", want: LocaleEN},
		{in: "en-US", want: LocaleEN},
		{in: "en_GB", want: LocaleEN},
		{in: "", want: LocaleEN},
		{in: "fr-FR", want: LocaleEN},
		{in: `zh" onclick="alert(1)`, want: LocaleEN},
		{in: `en"><script>alert(1)</script>`, want: LocaleEN},
	}
	for _, tc := range cases {
		if got := HTMLLang(tc.in); got != tc.want {
			t.Errorf("HTMLLang(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := HTMLLang(Language("zh-Hant-TW")); got != LocaleZH {
		t.Fatalf("HTMLLang(Language(zh-Hant-TW)) = %q, want %q", got, LocaleZH)
	}
	if got := HTMLLang(Language("en-US")); got != LocaleEN {
		t.Fatalf("HTMLLang(Language(en-US)) = %q, want %q", got, LocaleEN)
	}
}
