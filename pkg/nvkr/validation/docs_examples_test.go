// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// yamlBlock matches one fenced YAML block of a Markdown document.
var yamlBlock = regexp.MustCompile("(?s)```yaml\n(.*?)```")

// The complete registration examples in the design record and the guide load,
// so a reader who copies one into a catalog gets a registration NVKR accepts.
func TestDocumentedRegistrationsLoad(t *testing.T) {
	for _, document := range []string{"../../../docs/adr/0024-imported-validator-catalog.md", "../../../docs/artifact-testing.md"} {
		raw, err := os.ReadFile(document)
		if err != nil {
			t.Fatal(err)
		}
		examples := 0
		for _, match := range yamlBlock.FindAllStringSubmatch(string(raw), -1) {
			example := match[1]
			if !strings.Contains(example, "kind: ValidatorRegistration") {
				continue
			}
			examples++
			id := regexp.MustCompile(`(?m)^id: (\S+)$`).FindStringSubmatch(example)
			if id == nil {
				t.Fatalf("%s: example registration has no id:\n%s", document, example)
			}
			root := t.TempDir()
			writeCatalogFile(t, filepath.Join(root, filepath.FromSlash(id[1])+".yaml"), []byte(example))
			if _, err := LoadRegistrations(t.Context(), root); err != nil {
				t.Errorf("%s: example %s does not load: %v", document, id[1], err)
			}
		}
		if examples == 0 {
			t.Fatalf("%s has no registration example", document)
		}
	}
}
