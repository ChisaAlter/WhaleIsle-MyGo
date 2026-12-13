package main

import (
	"runtime"
	"testing"
)

func TestRunArgumentValidation(t *testing.T) {
	if runtime.GOOS != "windows" {
		if code := run(nil); code != 0 {
			t.Fatalf("non-windows run(nil) = %d, want 0", code)
		}
		if code := run([]string{"--unknown"}); code != 0 {
			t.Fatalf("non-windows run(--unknown) = %d, want 0", code)
		}
		return
	}

	cases := []struct {
		name string
		args []string
		want int
	}{
		{name: "no args", args: nil, want: 2},
		{name: "unknown flag", args: []string{"--unknown"}, want: 2},
		{name: "check installation missing args", args: []string{"--check-installation", "only-one"}, want: 2},
		{name: "quiesce installation missing args", args: []string{"--quiesce-installation", "only-one"}, want: 2},
		{name: "diagnose locks missing args", args: []string{"--diagnose-locks", "only-one"}, want: 2},
		{name: "remove owned notifications wrong arg count", args: []string{"--remove-owned-notifications"}, want: 2},
		{name: "remove owned notifications non-whaleisle path", args: []string{"--remove-owned-notifications", "relative/other.exe"}, want: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := run(tc.args); got != tc.want {
				t.Fatalf("run(%v) = %d, want %d", tc.args, got, tc.want)
			}
		})
	}
}
