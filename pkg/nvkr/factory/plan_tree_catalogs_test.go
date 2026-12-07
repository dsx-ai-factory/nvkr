// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPathTreeCatalogReferences(t *testing.T) {
	base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	decodeRef := func(raw []byte, err error) map[string]string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var ref map[string]string
		if err := json.Unmarshal(raw, &ref); err != nil {
			t.Fatal(err)
		}
		return ref
	}
	makeRef := func(name string) map[string]string {
		t.Helper()
		snapshot := *base
		snapshot.Metadata.Name = name
		return decodeRef(treeCatalogRecords(mustCanonical(t, snapshot), files, false))
	}
	first, second := makeRef("snapshot-a"), makeRef("snapshot-b")
	alias := decodeRef(storeTreeJSON(json.RawMessage(files[first["file"]]), files, "plan/catalog-alias"))
	ordered := func(a, b map[string]string) []map[string]string {
		if a["file"] > b["file"] {
			a, b = b, a
		}
		return []map[string]string{a, b}
	}
	ascending := ordered(first, second)
	for _, tc := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"ascending distinct identities", mustCanonical(t, ascending), ""},
		{"descending distinct paths", mustCanonical(t, []map[string]string{ascending[1], ascending[0]}), "unordered, duplicate or unsafe Plan snapshot"},
		{"duplicate derived identity at distinct paths", mustCanonical(t, ordered(first, alias)), "duplicate Plan snapshot identity"},
		{"unknown reference field", mustCanonical(t, []map[string]string{{"file": first["file"], "ignored": "value"}}), "invalid Plan snapshot reference"},
		{"case-folded file field", mustCanonical(t, []map[string]string{{"File": first["file"]}}), "invalid Plan snapshot reference"},
		{"missing file field", []byte(`[{}]`), "invalid Plan snapshot reference"},
		{"null reference", []byte(`[null]`), "invalid Plan snapshot reference"},
		{"non-string file", []byte(`[{"file":123}]`), "invalid Plan snapshot list"},
		{"duplicate file field", []byte(`[{"file":"` + first["file"] + `","file":"` + first["file"] + `"}]`), "invalid Plan snapshot list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := joinTreeCatalogs(t.Context(), tc.raw, files, pathListPlanTreeStorage)
			if tc.want == "" {
				if err != nil || len(got) != 2 {
					t.Fatal("valid ordered snapshots were not reconstructed", err)
				}
				return
			}
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wrong refusal: %v, want %q", err, tc.want)
			}
		})
	}
}
