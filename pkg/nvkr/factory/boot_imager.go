// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// bootImagerBinding returns the member/profile binding for an output the
// Environment selects as a boot imager, or nil for every other output.
//
// The profile comes from the Environment's own selection. The producer therefore
// does not test it against the bytes: the signed binding records the operator's
// claim that this member boots under that profile, and BuildImagerBundle checks
// only the PE/UKI layout and architecture. A producer that derives the profile
// from its own build (#516) replaces this claim; until then the profile names
// the acquisition lane, not a compatibility result.
func bootImagerBinding(plan *Plan, output string) (*delivery.BinaryBootBinding, error) {
	if plan == nil || plan.Environment.Publication == nil || plan.Environment.Publication.BootSelection == nil {
		return nil, nil
	}
	var binding *delivery.BinaryBootBinding
	for _, imager := range plan.Environment.Publication.BootSelection.Imagers {
		if imager.Output != output {
			continue
		}
		if binding != nil {
			return nil, e.New(e.CodeInvalidCatalog, "output %q is selected as a boot imager more than once", output)
		}
		binding = &delivery.BinaryBootBinding{Member: imager.Member, Profile: imager.Profile}
	}
	return binding, nil
}

// buildBinaryOutput packages a binary output. A selected boot imager goes
// through BuildImagerBundle so its captured bytes are inspected before the
// signed binding is written; the test-only mock binding keeps the plain
// builder because its synthetic imager is not a UKI.
func buildBinaryOutput(ctx context.Context, plan *Plan, output string, path string, request delivery.BinaryBundleRequest) error {
	if mock := localBootMockBinding(plan, output); mock != nil {
		request.Boot = mock
		_, err := delivery.BuildBinaryBundle(ctx, path, request)
		return err
	}
	binding, err := bootImagerBinding(plan, output)
	if err != nil {
		return err
	}
	if binding == nil {
		_, err = delivery.BuildBinaryBundle(ctx, path, request)
		return err
	}
	request.Boot = binding
	_, err = delivery.BuildImagerBundle(ctx, path, request)
	return err
}
