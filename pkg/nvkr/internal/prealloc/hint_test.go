// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package prealloc

import (
	"math"
	"testing"
)

func TestHint(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lengths []int
		want    int
	}{
		{"empty", nil, 0},
		{"zero", []int{0, 0}, 0},
		{"zero then positive", []int{0, 5}, 5},
		{"positive then zero", []int{5, 0}, 5},
		{"negative one", []int{1, -1}, 0},
		{"invalid", []int{1, math.MinInt}, 0},
		{"base and pairs", []int{7, 3, 3}, 13},
		{"below cap", []int{maxHint - 2, 1}, maxHint - 1},
		{"at cap", []int{maxHint - 1, 1}, maxHint},
		{"above cap", []int{maxHint - 1, 2}, maxHint},
		{"documented cap", []int{4097}, 4096},
		{"max int", []int{math.MaxInt}, maxHint},
		{"sum overflow", []int{1, math.MaxInt}, maxHint},
		{"pair overflow", []int{math.MaxInt/2 + 1, math.MaxInt/2 + 1}, maxHint},
		{"combined overflow", []int{2, math.MaxInt, math.MaxInt}, maxHint},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Hint(tc.lengths...); got != tc.want {
				t.Fatalf("Hint(%v) = %d, want %d", tc.lengths, got, tc.want)
			}
		})
	}
}
