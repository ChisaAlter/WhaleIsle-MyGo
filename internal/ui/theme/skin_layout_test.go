package theme

import "testing"

func TestSkinSidebarFontScalesWithInterfaceSize(t *testing.T) {
	old := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(old) })

	cases := []struct {
		family   string
		baseFont float32
	}{
		{"deepseek", 14},
		{"codex", 13},
		{"claude", 13},
	}
	for _, tc := range cases {
		for _, ifaceSize := range []float32{16, 20, 24} {
			p := Defaults()
			p.Light = tc.family
			p.Dark = tc.family
			p.Interface.Size = ifaceSize
			SetPreferences(p)
			got := ResolvedSkinLayout(IDSystem, false).SidebarFont
			want := tc.baseFont * ifaceSize / 16
			if got != want {
				t.Fatalf("family=%s interface=%g: SidebarFont=%g want %g", tc.family, ifaceSize, got, want)
			}
		}
	}
}
