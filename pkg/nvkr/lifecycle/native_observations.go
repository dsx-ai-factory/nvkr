// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

// nativeObservationSlots selects observation work only after factory's original
// execution owner confirms each named payload closure completed. The frozen Run
// requirements remain unchanged. A partial observation binds the typed payload;
// it makes no claim about membership in a complete outer publication root.
func nativeObservationSlots(expected []requiredOutput, completed []string) []requiredOutput {
	selected := make(map[string]bool, len(completed))
	for _, name := range completed {
		selected[name] = true
	}
	var slots []requiredOutput
	for _, slot := range cloneRequired(expected) {
		if selected[slot.Name] {
			slot.ArtifactID = slot.MemberArtifactID
			slots = append(slots, slot)
		}
	}
	return slots
}
