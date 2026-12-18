// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import "slices"

const runtimeIdentityAbsentDetail = "container runtime identity was not observed"
const runtimeDigestAbsentDetail = "container runtime image ID yields no named digest"

// Each rule reports one missing measurement per snapshot, regardless of how
// many rows match. These gaps say nothing about whether a list was complete.
var rowGapRules = [...]struct {
	gap     Gap
	applies func(ContainerImage) bool
}{
	{
		gap:     Gap{Code: GapRuntimeIdentityAbsent, Detail: runtimeIdentityAbsentDetail},
		applies: func(row ContainerImage) bool { return row.Status != RowObserved },
	},
	{
		gap:     Gap{Code: GapRuntimeDigestAbsent, Detail: runtimeDigestAbsentDetail},
		applies: func(row ContainerImage) bool { return row.Status == RowObserved && row.Digest == "" },
	},
}

func (s *Snapshot) addRowGaps() {
	for _, rule := range rowGapRules {
		if slices.ContainsFunc(s.Containers, rule.applies) {
			s.Gaps = append(s.Gaps, rule.gap)
		}
	}
}

func isRowMeasurementGap(code string) bool {
	for _, rule := range rowGapRules {
		if rule.gap.Code == code {
			return true
		}
	}
	return false
}
