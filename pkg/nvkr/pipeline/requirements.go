// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// rejectUnsupportedExecutionRequirements is the admission boundary until an
// adapter can authenticate and enforce the compiler-selected Environment class on
// the realized runtime. Structural validation and identity inspection remain
// available, but no adapter may silently ignore a request. ExecNode separately
// enforces timeout-only requests, which do not select a class or request capacity.
func rejectUnsupportedExecutionRequirements(nodes []ir.Node, adapter string) error {
	for _, node := range nodes {
		if node.Requirements != nil {
			return e.New(e.CodeEngineCapability,
				"%s cannot enforce execution requirements for node %q", adapter, node.ID)
		}
	}
	return nil
}
