package schedule

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestWindowsScheduleZoneMapping(t *testing.T) {
	for key, want := range map[string]string{
		"China Standard Time":   "Asia/Shanghai",
		"Pacific Standard Time": "America/Los_Angeles",
		"India Standard Time":   "Asia/Calcutta",
		"GMT Standard Time":     "Europe/London",
		"UTC":                   "Etc/UTC",
		"not a Windows zone":    "",
		"中国标准时间":                "",
		"PST":                   "",
	} {
		if got := WindowsTimeZone(key); got != want {
			t.Errorf("%q: got %q want %q", key, got, want)
		}
	}
	for key, zone := range windowsScheduleZones {
		if _, err := time.LoadLocation(zone); err != nil {
			t.Errorf("%s -> %s unavailable: %v", key, zone, err)
		}
	}
	loc, _ := time.LoadLocation(WindowsTimeZone("Pacific Standard Time"))
	_, winter := time.Date(2026, 1, 15, 12, 0, 0, 0, loc).Zone()
	_, summer := time.Date(2026, 7, 15, 12, 0, 0, 0, loc).Zone()
	if winter != -8*3600 || summer != -7*3600 {
		t.Fatal("mapping must retain DST rules, not a fixed offset")
	}
}

func TestRecentTimeZonesPersistence(t *testing.T) {
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())
	r := LoadRecentTimeZones("Asia/Shanghai")
	if strings.Join(r, ",") != "Asia/Shanghai,UTC" {
		t.Fatalf("initial recent zones = %v", r)
	}
	for _, z := range []string{"Europe/London", "America/New_York", "Asia/Tokyo", "Europe/Paris", "UTC", "Asia/Tokyo"} {
		r = RememberTimeZone(r, z)
	}
	got := LoadRecentTimeZones("UTC")
	if len(got) != 5 || got[0] != "Asia/Tokyo" || got[1] != "UTC" {
		t.Fatalf("persisted recent zones = %v", got)
	}
}
