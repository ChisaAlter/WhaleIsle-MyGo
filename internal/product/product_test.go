package product

import "testing"

func TestProductIdentityConstants(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"Name", Name, "鲸屿 MyGo"},
		{"EnglishName", EnglishName, "Whale Isle MyGo"},
		{"AppID", AppID, "ai.deepseek.harness.gui.mygo"},
		{"InstallDir", InstallDir, "WhaleIsle-MyGo"},
		{"LegacyNativeName", LegacyNativeName, "MyGo鲸屿"},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
