// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qualificationorigin

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The committed detached Cosign material came from a real worker artifact (see
// its provenance.json). Packing the four files the way the workflow artifact
// does and unpacking them by name must return the identical bytes: any
// re-encoding here would break the signature, certificate or bundle binding.
func TestUnpackNativeSmokePreservesDetachedCosignBytes(t *testing.T) {
	const dir = "../../../testdata/detached-cosign-interop"
	files := map[string][]byte{}
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for _, name := range []string{"worker.json", "worker.sig", "worker.pem", "worker.bundle.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = raw
		member, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := unpackNativeSmoke(t.Context(), archive.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for name, pair := range map[string][2][]byte{
		"worker.json": {files["worker.json"], got.Document}, "worker.sig": {files["worker.sig"], got.Signature},
		"worker.pem": {files["worker.pem"], got.Certificate}, "worker.bundle.json": {files["worker.bundle.json"], got.Bundle},
	} {
		if !bytes.Equal(pair[0], pair[1]) {
			t.Errorf("%s changed across the artifact archive round trip", name)
		}
	}
}
