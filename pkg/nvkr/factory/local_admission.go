// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import "context"

// AdmitLocalPlan validates the complete Plan against static local-executor
// capabilities without probing the invoking host, filesystem or runtime. It does
// not admit runtime resources or grant execution authority; RunLocal still owns
// those observations and the complete execution admission.
// Internal-runtime formats, consumer shapes and declared Docker requirements
// are checked across the full Plan, independently of any later native selection.
func AdmitLocalPlan(ctx context.Context, plan *Plan) error {
	if err := admitLocalPlanBase(ctx, plan); err != nil {
		return err
	}
	return admitLocalInternalToolCapabilities(plan, nil)
}
