package pty

import "testing"

func TestParseLinuxProcStat(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		pgrp    int
		session int
		ok      bool
	}{
		{
			name:    "normal",
			input:   "1234 (sleep) S 1000 1234 1000 34816 1000 4194304",
			pgrp:    1234,
			session: 1000,
			ok:      true,
		},
		{
			name:    "comm with spaces and right parens",
			input:   "5678 (my (weird) proc ) name) S 2000 5678 2000 0 -1",
			pgrp:    5678,
			session: 2000,
			ok:      true,
		},
		{
			name:  "missing closing paren",
			input: "1234 (broken S 1000 1234 1000",
			ok:    false,
		},
		{
			name:  "too few fields",
			input: "1234 (short) S 1000 1234",
			ok:    false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pgrp, session, ok := parseLinuxProcStat([]byte(tc.input))
			if ok != tc.ok || pgrp != tc.pgrp || session != tc.session {
				t.Fatalf("parseLinuxProcStat(%q) = (%d, %d, %v), want (%d, %d, %v)",
					tc.input, pgrp, session, ok, tc.pgrp, tc.session, tc.ok)
			}
		})
	}
}
