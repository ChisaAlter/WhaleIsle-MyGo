package config

import "testing"

func TestGlassThemeSnapshotIsDetached(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) { theme := true; c.GlassTheme = &theme }); err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	*got.GlassTheme = false
	if !*s.Get().GlassTheme {
		t.Fatal("Get returned store-owned GlassTheme pointer")
	}
}
