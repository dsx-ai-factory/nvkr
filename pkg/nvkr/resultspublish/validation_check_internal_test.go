// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish

import (
	"errors"
	"maps"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

// A target whose executor has no row in the result table is refused as
// unsupported before its result is read. Today the plan admits only executors
// that have a row, so the row is removed to reach the check.
func TestCheckValidationRefusesAnExecutorWithNoRow(t *testing.T) {
	saved := resultRules
	t.Cleanup(func() { resultRules = saved })
	resultRules = maps.Clone(saved)
	delete(resultRules, validationplan.ExecutorNVKEE2EGoTest)
	plan, err := validationplan.Plan{SchemaVersion: validationplan.SchemaVersion, QualificationAuthority: validationplan.AuthorityNone,
		Release: validationplan.ReleaseRef{Reference: "registry.example.test/nvkr/releases@sha256:" + strings.Repeat("1", 64)},
		Targets: []validationplan.Target{{ID: "e2e/a", Executor: validationplan.ExecutorNVKEE2EGoTest,
			Inputs: validationplan.Inputs{Suite: "nvke/e2e", TestEnv: "forge", Components: map[string]validationplan.Component{
				"cli": {Reference: "registry.example.test/nvkectl@sha256:" + strings.Repeat("a", 64), Origin: validationplan.OriginRelease}}},
			Source: validationplan.Source{Planner: "nvke-qualify"}}}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	_, err = CheckValidation(plan, "e2e/a", []byte("not json"))
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeUnsupported || !strings.Contains(err.Error(), "no entry in the validation result table") {
		t.Fatalf("%v", err)
	}
}
