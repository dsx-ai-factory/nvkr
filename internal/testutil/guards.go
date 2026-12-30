// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testutil

import (
	"errors"
	"fmt"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// GuardCase changes one condition in an otherwise valid input.
type GuardCase[T any] struct {
	Name        string
	Change      func(*T)
	Code        e.Code
	Detail      string
	CauseDetail string
}

// CheckGuards requires a successful control, then checks each mutation against
// the outermost coded error. Detail matches only that error's message. Set
// CauseDetail to also require a specific wrapped cause. The baseline function
// must return a fresh input each time.
func CheckGuards[T any](baseline func() T, check func(T) error, cases []GuardCase[T]) error {
	if len(cases) == 0 {
		return errors.New("no guard cases")
	}
	if err := check(baseline()); err != nil {
		return fmt.Errorf("invalid baseline: %w", err)
	}
	var failures []error
	for _, tc := range cases {
		if tc.Change == nil || tc.Code == "" || strings.TrimSpace(tc.Detail) == "" {
			return fmt.Errorf("%s: guard case requires a mutation, code and detail", tc.Name)
		}
		input := baseline()
		tc.Change(&input)
		err := check(input)
		var coded *e.Error
		if !errors.As(err, &coded) || coded.Code != tc.Code || !strings.Contains(coded.Msg, tc.Detail) {
			failures = append(failures, fmt.Errorf("%s: got %v, want %s with detail containing %q", tc.Name, err, tc.Code, tc.Detail))
			continue
		}
		if tc.CauseDetail != "" {
			var cause string
			if inner, ok := coded.Err.(*e.Error); ok {
				cause = inner.Msg
			} else if coded.Err != nil {
				cause = coded.Err.Error()
			}
			if strings.TrimSpace(tc.CauseDetail) == "" || !strings.Contains(cause, tc.CauseDetail) {
				failures = append(failures, fmt.Errorf("%s: got %v, want cause containing %q", tc.Name, err, tc.CauseDetail))
			}
		}
	}
	return errors.Join(failures...)
}
