// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"

type requiredProducerBinding struct{ id, target, component string }

func requiredProducerBindings(slot requiredOutput) ([]requiredProducerBinding, error) {
	var bindings []requiredProducerBinding
	if slot.ExecutableIndex != nil {
		if slot.Kind != OutputExecutable || slot.ImageIndex != nil || slot.Derived != nil {
			return nil, e.New(e.CodeVerifyFailed, "executable index requirements on another output kind")
		}
		if err := slot.ExecutableIndex.ValidateFor(slot.Name, slot.BuildDigest, slot.Components); err != nil {
			return nil, err
		}
		for _, child := range slot.ExecutableIndex.Children {
			for _, component := range child.Components {
				bindings = append(bindings, requiredProducerBinding{id: "result/" + child.BuildTarget + "/" + component, target: child.BuildTarget, component: component})
			}
		}
		return bindings, nil
	}
	if slot.ImageIndex == nil {
		for _, component := range slot.Components {
			bindings = append(bindings, requiredProducerBinding{id: "result/" + slot.Name + "/" + component, target: slot.Name, component: component})
		}
		return bindings, nil
	}
	if slot.Kind != OutputOCI {
		return nil, e.New(e.CodeVerifyFailed, "image index requirements on non-image output")
	}
	if err := slot.ImageIndex.ValidateFor(slot.Name, slot.BuildDigest, slot.Components); err != nil {
		return nil, err
	}
	for _, child := range slot.ImageIndex.Children {
		bindings = append(bindings, requiredProducerBinding{id: child.ResultArtifactID, target: child.BuildTarget, component: child.Component})
	}
	return bindings, nil
}
