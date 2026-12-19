package main

import (
	"slices"
	"testing"
)

func TestMedianOddEvenUnsortedAndImmutable(t *testing.T) {
	cases := []struct {
		name string
		in   []uint64
		want uint64
	}{
		{name: "single", in: []uint64{42}, want: 42},
		{name: "odd unsorted", in: []uint64{300, 100, 200}, want: 200},
		{name: "even unsorted", in: []uint64{400, 100, 300, 200}, want: 250},
		{name: "duplicates", in: []uint64{50, 10, 50, 90, 50}, want: 50},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := slices.Clone(tc.in)
			if got := median(tc.in); got != tc.want {
				t.Fatalf("median(%v) = %d, want %d", tc.in, got, tc.want)
			}
			if !slices.Equal(tc.in, orig) {
				t.Fatalf("median mutated input slice: got %v, want %v", tc.in, orig)
			}
		})
	}
}
