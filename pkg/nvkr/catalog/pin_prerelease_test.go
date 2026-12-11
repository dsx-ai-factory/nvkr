// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"errors"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// A constraint that names exactly one pre-release version selects that tag, so a source
// reviewed onto a release candidate resolves to it again on every refresh. Nothing else
// reaches a pre-release.
func TestSelectTagForSourceExactPreReleaseConstraint(t *testing.T) {
	tags := []string{
		"v0.24.1", "v0.25.0-beta.6", "v0.25.0-rc.3", "v0.25.0-rc.4", "v0.25.1", "v0.25.2-rc.1", "v0.26.0-rc.1",
		"cli/v0.1.0-rc.2", "cli/v0.25.0-rc.4",
	}
	tests := []struct {
		name string
		src  Source
		want string // empty means the selection must fail with CodeNoMatch
	}{
		{"the exact candidate", Source{Constraint: "v0.25.0-rc.4"}, "v0.25.0-rc.4"},
		{"without the leading v", Source{Constraint: "0.25.0-rc.4"}, "v0.25.0-rc.4"},
		{"a neighboring candidate is not the one named", Source{Constraint: "v0.25.0-rc.5"}, ""},
		{"an earlier candidate that exists", Source{Constraint: "v0.25.0-rc.3"}, "v0.25.0-rc.3"},
		{"a range still takes the newest stable tag", Source{Constraint: "0.25.x"}, "v0.25.1"},
		{"a range never reaches a candidate", Source{Constraint: "0.26.x"}, ""},
		{"a stable constraint is unchanged", Source{Constraint: "v0.24.1"}, "v0.24.1"},
		{"a module source takes its own prefixed tag", Source{TagPrefix: "cli/", Constraint: "v0.1.0-rc.2"}, "cli/v0.1.0-rc.2"},
		{"a module source never takes the root tag", Source{TagPrefix: "cli/", Constraint: "v0.25.0-rc.3"}, ""},
		{"a root source never takes a module's tag", Source{Constraint: "v0.1.0-rc.2"}, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := SelectTagForSource(tags, test.src)
			if test.want == "" {
				var coded *e.Error
				if err == nil || !errors.As(err, &coded) || coded.Code != e.CodeNoMatch {
					t.Fatalf("selected %q with err %v, want a CodeNoMatch refusal", got, err)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("selected %q with err %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestExactPreRelease(t *testing.T) {
	tests := []struct {
		constraint string
		want       string
		ok         bool
	}{
		{"v0.25.0-rc.4", "0.25.0-rc.4", true},
		{"0.25.0-rc.4", "0.25.0-rc.4", true},
		{"v1.2.3-beta", "1.2.3-beta", true},
		{"cli/v0.1.0-rc.2", "0.1.0-rc.2", true},
		{"v1.2.3-rc-1.x2", "1.2.3-rc-1.x2", true},
		{"v0.25.0", "", false},
		{"0.25.x", "", false},
		{"1.x", "", false},
		{"0.25-rc.1", "", false},
		{"v0.25.0-", "", false},
		{"v0.25.0-rc..4", "", false},
		{"v0.25.0-rc.4+build", "", false},
		{"v0.25.0-rc.4 ", "", false},
		{"vx.y.z-rc.1", "", false},
		{"", "", false},
	}
	for _, test := range tests {
		got, ok := exactPreRelease(test.constraint)
		if ok != test.ok || got != test.want {
			t.Errorf("exactPreRelease(%q) = (%q, %v), want (%q, %v)", test.constraint, got, ok, test.want, test.ok)
		}
	}
}
