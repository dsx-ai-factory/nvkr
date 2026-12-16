// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package prealloc bounds capacity hints and checks exact allocation sizes.
package prealloc

// maxHint limits the initial request in map entries or slice elements, not bytes.
const maxHint = 4096

// Hint sums nonnegative lengths up to maxHint for use as a slice capacity or
// map hint, never a length or processing limit. For pairs, pass the count
// twice so no unchecked arithmetic happens before the call.
func Hint(lengths ...int) int {
	total := 0
	for _, length := range lengths {
		if length < 0 {
			return 0
		}
		if length >= maxHint-total {
			return maxHint
		}
		total += length
	}
	return total
}

// AddWithin returns the exact sum of two nonnegative byte counts if it fits
// the caller's limit. Unlike Hint, it never truncates a required length.
func AddWithin(a, b, limit int64) (int64, bool) {
	if a < 0 || b < 0 || a > limit || b > limit-a {
		return 0, false
	}
	return a + b, true
}
