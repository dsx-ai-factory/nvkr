// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationorigin"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/trust"
)

// Opt-in (issue #236): carries a real worker's detached Cosign material through
// the aggregate staging step and the stock pinned verifier. Needs Linux (the
// stock verifier executes Cosign from a sealed descriptor), a pinned Cosign
// binary in NVKR_TEST_COSIGN_BINARY, and NVKR_TEST_COSIGN_NETWORK=1 for read-only
// Sigstore access. Nothing is signed. See DEVELOPMENT.md, "Detached Cosign
// interoperability". The fixture's report must stay decodable by the current
// worker schema; if that schema changes, this fails and the fixture is stale.
func TestAuthenticateNativeSmokeArtifactWithRealDetachedCosign(t *testing.T) {
	binary := os.Getenv("NVKR_TEST_COSIGN_BINARY")
	if binary == "" || os.Getenv("NVKR_TEST_COSIGN_NETWORK") != "1" {
		t.Skip("set NVKR_TEST_COSIGN_BINARY and NVKR_TEST_COSIGN_NETWORK=1 to verify real detached Cosign material")
	}
	if runtime.GOOS != "linux" {
		t.Skip("the stock pinned verifier requires Linux anonymous descriptor execution")
	}
	binary, err := exec.LookPath(binary)
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(executable)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	t.Logf("cosign binary %s %s", binary, digest)

	const dir = "../../../testdata/detached-cosign-interop"
	read := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	var provenance struct {
		Source struct {
			HeadSHA string `json:"headSha"`
		} `json:"source"`
		Signer struct {
			CertificateIdentity string `json:"certificateIdentity"`
			OIDCIssuer          string `json:"oidcIssuer"`
			RunInvocationURI    string `json:"runInvocationUri"`
			BuildConfigURI      string `json:"buildConfigUri"`
		} `json:"signer"`
	}
	if err := json.Unmarshal(read("provenance.json"), &provenance); err != nil {
		t.Fatal(err)
	}
	verifier, err := sign.NewPinnedCosignVerifier(binary, digest)
	if err != nil {
		t.Fatal(err)
	}
	authenticator, err := trust.NewDocumentAuthenticator(verifier, trust.JSONSchema[NativeToolSmokeReport](NativeToolSmokeSchema))
	if err != nil {
		t.Fatal(err)
	}
	role, err := trust.NewRolePolicy(trust.RoleToolSmokeWorker,
		trust.Store{OperatorIdentities: []string{provenance.Signer.CertificateIdentity}}, provenance.Signer.OIDCIssuer)
	if err != nil {
		t.Fatal(err)
	}
	constraints := trust.GitHubInvocationConstraints{RunInvocationURI: provenance.Signer.RunInvocationURI,
		BuildConfigURI: provenance.Signer.BuildConfigURI, BuildConfigDigest: provenance.Source.HeadSHA}
	artifact := func() qualificationorigin.NativeSmokeArtifact {
		return qualificationorigin.NativeSmokeArtifact{Platform: "linux/amd64",
			Document: read("worker.json"), Signature: read("worker.sig"),
			Certificate: read("worker.pem"), Bundle: read("worker.bundle.json")}
	}

	t.Run("exact bytes", func(t *testing.T) {
		ctx, cancel := interopContext(t)
		defer cancel()
		report, err := authenticateNativeSmokeArtifact(ctx, authenticator, role, constraints, artifact())
		if err != nil {
			t.Fatalf("real detached material was refused through aggregate staging: %v", err)
		}
		if report.Platform != "linux/amd64" {
			t.Fatalf("platform %q", report.Platform)
		}
	})
	t.Run("changed bundle byte", func(t *testing.T) {
		ctx, cancel := interopContext(t)
		defer cancel()
		changed := artifact()
		changed.Bundle = append(changed.Bundle, '\n')
		_, err := authenticateNativeSmokeArtifact(ctx, authenticator, role, constraints, changed)
		if err == nil {
			t.Fatal("a changed bundle was accepted through aggregate staging")
		}
		if ctx.Err() != nil || !strings.Contains(err.Error(), "NVKR-E-SIGNATURE-INVALID") {
			t.Fatalf("want an NVKR signature refusal of the changed bundle, got: %v", err)
		}
	})
	t.Run("wrong run invocation", func(t *testing.T) {
		ctx, cancel := interopContext(t)
		defer cancel()
		wrong := constraints
		wrong.RunInvocationURI = provenance.Signer.RunInvocationURI + "0"
		_, err := authenticateNativeSmokeArtifact(ctx, authenticator, role, wrong, artifact())
		if err == nil {
			t.Fatal("a different independently supplied run invocation was accepted")
		}
		if ctx.Err() != nil {
			t.Fatalf("refusal came from a timeout, not from the run invocation mismatch: %v", err)
		}
	})
}

func interopContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(t.Context(), 120*time.Second)
}
