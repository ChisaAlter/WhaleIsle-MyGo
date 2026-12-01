package schedule

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata"

	"whaleisle/internal/paths"
)

// SystemTimeZone returns the OS's IANA time zone identity without inferring
// from locale or fixed UTC offset. Windows uses the stable system key mapped
// via CLDR; unrecognized or custom configurations fall back to UTC.
func SystemTimeZone() string {
	candidates := []string{strings.TrimPrefix(os.Getenv("TZ"), ":"), platformScheduleZone(), time.Local.String()}
	if link, err := os.Readlink("/etc/localtime"); err == nil {
		if at := strings.LastIndex(link, "zoneinfo/"); at >= 0 {
			candidates = append(candidates, link[at+len("zoneinfo/"):])
		}
	}
	if data, err := os.ReadFile("/etc/timezone"); err == nil {
		candidates = append(candidates, strings.TrimSpace(string(data)))
	}
	for _, zone := range candidates {
		if zone != "UTC" && !strings.Contains(zone, "/") {
			continue
		}
		if _, err := time.LoadLocation(zone); err == nil {
			return zone
		}
	}
	return "UTC"
}

func recentZonePath() string {
	return filepath.Join(paths.UserDataDir(), "schedule-recent-time-zones.json")
}

// LoadRecentTimeZones loads up to 5 valid recently selected IANA zones from
// local user data, seeding with system (and UTC when distinct) when empty.
func LoadRecentTimeZones(system string) []string {
	var values []string
	data, err := os.ReadFile(recentZonePath())
	if err == nil {
		_ = json.Unmarshal(data, &values)
	}
	result := []string{}
	for _, zone := range values {
		if _, err := time.LoadLocation(zone); err != nil || zone == "" {
			continue
		}
		if !containsZone(result, zone) {
			result = append(result, zone)
		}
		if len(result) == 5 {
			break
		}
	}
	if len(result) == 0 {
		result = []string{system}
		if system != "UTC" {
			result = append(result, "UTC")
		}
	}
	return result
}

func containsZone(zones []string, zone string) bool {
	for _, z := range zones {
		if z == zone {
			return true
		}
	}
	return false
}

// RememberTimeZone records zone at the front of the 5-item recent zone list
// and persists it best-effort so storage errors never block schedule edits.
func RememberTimeZone(recent []string, zone string) []string {
	next := []string{zone}
	for _, z := range recent {
		if z != zone && !containsZone(next, z) {
			next = append(next, z)
		}
		if len(next) == 5 {
			break
		}
	}
	data, _ := json.Marshal(next)
	if os.MkdirAll(filepath.Dir(recentZonePath()), 0700) == nil {
		_ = os.WriteFile(recentZonePath(), data, 0600)
	}
	return next
}
