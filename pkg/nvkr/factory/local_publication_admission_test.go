// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

func localPublicationPlan(t *testing.T, edits ...func(*authored.Environment)) *Plan {
	t.Helper()
	base := signedTestPlan(t, cosignSigningProfile(), Target{Kind: TargetOCI, Ref: "127.0.0.1:5000/nvkr-tools:latest", Anonymous: true, PlainHTTP: true})
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	environment := base.Environment.Clone()
	environment.RunsOn = "" // a GitHub runner label is not local execution
	environment.Signing = &authored.Signing{Mode: SigningModeCosign, Identity: "^" + regexp.QuoteMeta(authored.LocalKeyIdentity) + "$", Issuer: authored.LocalKeyIssuer}
	environment.LocalPublication = &authored.LocalPublication{Signer: authored.LocalSignerEphemeralKey,
		PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}
	for _, edit := range edits {
		edit(&environment)
	}
	stack, err := catalog.ApplyStack(base.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), base.Definition, environment, stack, base.GeneratorVersion)
	if err != nil {
		t.Fatal(err)
	}
	plan.DefinitionPath, plan.EnvironmentPath = base.DefinitionPath, base.EnvironmentPath
	return plan
}

func TestLocalPublicationPlanClaimsLocalExecution(t *testing.T) {
	plan := localPublicationPlan(t)
	if plan.Qualification != TierLocalExecution {
		t.Fatalf("local publication Plan claims %q, want %q", plan.Qualification, TierLocalExecution)
	}
	if err := AdmitLocalPlan(t.Context(), plan); err != nil {
		t.Fatalf("local execution refused the profile: %v", err)
	}
	forged := *plan
	forged.Qualification = TierPipelineAttested
	assertFactoryErrorCode(t, forged.Validate(), e.CodeInvalidCatalog)
}

func assertProfileRefusal(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "Environment.localPublication") {
		t.Fatalf("generation refusal did not come from the profile guard: %v", err)
	}
}

func TestLocalPublicationRefusesEveryGenerationEngine(t *testing.T) {
	plan := localPublicationPlan(t)
	for _, engine := range []string{EngineGitHub, EngineGitLab, EngineTekton} {
		t.Run(engine, func(t *testing.T) {
			forbidGenerationSeam(t) // the profile guard, not a downstream renderer, must refuse
			root := filepath.Join(t.TempDir(), "generated")
			bundle, err := Render(t.Context(), plan, engine)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			assertProfileRefusal(t, err)
			if bundle != nil {
				t.Fatal("refused generation returned a bundle")
			}
			err = CheckGenerated(t.Context(), plan, engine, root)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			assertProfileRefusal(t, err)
			_, err = Generate(t.Context(), plan, engine, root, false)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			assertProfileRefusal(t, err)
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatal("refused generation wrote output", err)
			}
		})
	}
	// The GitHub renderer refuses this conflicting Plan for Tekton first, so only the
	// check-mode entry guard can return the profile diagnostic.
	conflicting := *plan
	conflicting.Environment = plan.Environment.Clone()
	conflicting.Environment.Tekton = &authored.TektonExecution{}
	assertProfileRefusal(t, CheckGenerated(t.Context(), &conflicting, EngineGitHub, filepath.Join(t.TempDir(), "generated")))
	// The exported renderers refuse the profile independently of the engine seam.
	bundle, err := RenderGitHub(t.Context(), plan)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if bundle != nil {
		t.Fatal("GitHub renderer returned a bundle for the local publication profile")
	}
	_, err = RenderGitLab(t.Context(), plan)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
}

func TestLocalPublicationRunAdmission(t *testing.T) {
	plan := localPublicationPlan(t)
	t.Chdir(t.TempDir())
	// A publishing Run with no signing key is refused by the profile on every host.
	t.Setenv(LocalSigningKeyVariable, "")
	t.Setenv("GITHUB_ACTIONS", "")
	workspace := filepath.Join(".nvkr", "must-not-exist")
	options := withLocalDefaults(LocalRunOptions{Workspace: workspace, Publish: true, Runtime: "/nonexistent/nvkr-runtime/" + plan.Environment.RuntimeBinary()})
	refused := map[bool]e.Code{true: e.CodeTrustPolicyMissing, false: e.CodeEngineCapability}[runtime.GOOS == "linux"]
	err := AdmitLocal(t.Context(), plan, options)
	assertFactoryErrorCode(t, err, refused)
	if !strings.Contains(err.Error(), "local publication profile") {
		t.Fatalf("AdmitLocal refusal did not come from the profile: %v", err)
	}
	if _, err := os.Stat(".nvkr"); !os.IsNotExist(err) {
		t.Fatal("refused local publication touched the workspace", err)
	}
	// VM execution enters runLocal without AdmitLocal, so its own guard must refuse.
	calls := 0
	deps := localRunDeps{makeDisk: func(*Plan, *LocalRunOptions) diskProducerCallback {
		calls++
		return nil
	}, prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) {
		calls++
		return nil, nil
	}}
	result, err := runLocal(t.Context(), plan, options, deps)
	assertFactoryErrorCode(t, err, refused)
	if !strings.Contains(err.Error(), "local publication profile") {
		t.Fatalf("runLocal refusal did not come from the profile: %v", err)
	}
	if result != nil || calls != 0 {
		t.Fatalf("refused profile reached execution: result=%v callbacks=%d", result, calls)
	}
	if _, err := os.Stat(".nvkr"); !os.IsNotExist(err) {
		t.Fatal("refused runLocal touched the workspace", err)
	}
	// The normal entry point returns the static graph for a publishing dry run on any host.
	// Snapshot the expected graph first, so a call that drops input nodes cannot shrink it.
	planned := make(map[string]string, len(plan.Graph.Nodes))
	for _, node := range plan.Graph.Nodes {
		planned[node.ID] = node.Kind
	}
	want := len(planned)
	options.DryRun = true
	result, err = RunLocal(t.Context(), plan, options)
	if err != nil || result == nil {
		t.Fatalf("profile dry run with publication unavailable: %v", err)
	}
	defer result.Close()
	// Publication was requested, so every planned node, publication included, is listed as dry-run.
	if len(result.Nodes) != want {
		t.Fatalf("profile dry run listed %d nodes, want %d", len(result.Nodes), want)
	}
	publication := 0
	for _, node := range result.Nodes {
		// Equal counts and one match per planned ID mean the result lists exactly the planned nodes.
		kind, ok := planned[node.ID]
		if !ok {
			t.Fatalf("profile dry run listed unplanned or repeated node %s", node.ID)
		}
		if kind != node.Kind {
			t.Fatalf("profile dry run node %s kind = %q, want %q", node.ID, node.Kind, kind)
		}
		delete(planned, node.ID)
		if node.Status != "dry-run" {
			t.Fatalf("profile dry run node %s status = %q, want dry-run", node.ID, node.Status)
		}
		if requiresPublication(node.Kind) {
			publication++
		}
	}
	if publication == 0 {
		t.Fatal("profile dry run listed no publication node")
	}
	if _, err := os.Stat(".nvkr"); !os.IsNotExist(err) {
		t.Fatal("profile dry run touched the workspace", err)
	}
	key := filepath.Join(t.TempDir(), "cosign.key")
	if err := os.WriteFile(key, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	sized := func(name string, size int) string {
		path := filepath.Join(filepath.Dir(key), name)
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	sigstore := localPublicationPlan(t, func(environment *authored.Environment) {
		environment.Signing.Identity = "^" + regexp.QuoteMeta(authored.LocalSigstoreIdentity) + "$"
		environment.Signing.Issuer = authored.LocalSigstoreIssuer
		environment.LocalPublication = &authored.LocalPublication{Signer: authored.LocalSignerPrivateSigstore, TrustedRoot: "sha256:" + strings.Repeat("a", 64)}
	})
	// A relative path must be refused for being relative, not for being absent.
	if err := os.WriteFile("cosign.key", []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyless := localPublicationPlan(t, func(environment *authored.Environment) {
		environment.Signing.Identity = "^" + regexp.QuoteMeta("developer@example.com") + "$"
		environment.Signing.Issuer = "https://accounts.google.com"
		environment.LocalPublication = &authored.LocalPublication{Signer: authored.LocalSignerPublicKeyless}
	})
	// Every non-dry-run row is refused off Linux before its own check.
	for _, tc := range []struct {
		name    string
		plan    *Plan
		key     string
		actions string
		options LocalRunOptions
		code    e.Code
	}{
		{"dry run lists the graph", plan, "", "", LocalRunOptions{Publish: true, DryRun: true}, ""},
		{"build only", plan, "", "", LocalRunOptions{}, linux("")},
		{"publish with the ephemeral key", plan, key, "", LocalRunOptions{Publish: true}, linux("")},
		{"publish without a key", plan, "", "", LocalRunOptions{Publish: true}, linux(e.CodeTrustPolicyMissing)},
		{"publish with a relative key path", plan, "cosign.key", "", LocalRunOptions{Publish: true}, linux(e.CodeTrustPolicyMissing)},
		{"publish with a missing key", plan, key + ".missing", "", LocalRunOptions{Publish: true}, linux(e.CodeTrustPolicyMissing)},
		{"publish with a key directory", plan, filepath.Dir(key), "", LocalRunOptions{Publish: true}, linux(e.CodeTrustPolicyMissing)},
		{"publish with an empty key", plan, sized("empty.key", 0), "", LocalRunOptions{Publish: true}, linux(e.CodeTrustPolicyMissing)},
		{"publish with a key at the signer bound", plan, sized("bound.key", sign.MaxLocalKeyBytes), "", LocalRunOptions{Publish: true}, linux("")},
		{"publish with an oversized key", plan, sized("oversized.key", sign.MaxLocalKeyBytes+1), "", LocalRunOptions{Publish: true}, linux(e.CodeTrustPolicyMissing)},
		{"publish inside GitHub Actions", plan, key, "true", LocalRunOptions{Publish: true}, linux(e.CodeEngineCapability)},
		{"publish with private Sigstore", sigstore, key, "", LocalRunOptions{Publish: true}, linux(e.CodeEngineCapability)},
		{"publish with public keyless", keyless, key, "", LocalRunOptions{Publish: true}, linux(e.CodeEngineCapability)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(LocalSigningKeyVariable, tc.key)
			t.Setenv("GITHUB_ACTIONS", tc.actions)
			err := admitLocalPublicationProfile(tc.plan, tc.options)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, tc.code)
			// A deferred signer is refused for itself, with a key present and no hosted marker.
			if signer := tc.plan.Environment.LocalPublication.Signer; runtime.GOOS == "linux" && signer != authored.LocalSignerEphemeralKey &&
				!strings.Contains(err.Error(), signer+" signing is not implemented") {
				t.Fatalf("%s signer refused for another reason: %v", signer, err)
			}
		})
	}
}

// linux maps an expected refusal to the profile's Linux gate on other hosts.
func linux(code e.Code) e.Code {
	return map[bool]e.Code{true: code, false: e.CodeEngineCapability}[runtime.GOOS == "linux"]
}

// A profile Run copies its full mirror locally, but only through the
// lifecycle executor; without it the Run is refused before any work.
func TestLocalPublicationAdmitsFullMirrorThroughItsExecutor(t *testing.T) {
	plan := localPublicationPlan(t, func(environment *authored.Environment) {
		environment.APIVersion = authored.EnvironmentObjectStoresAPIVersion
		environment.Publication.ObjectStores = []authored.ObjectStoreDestination{{Name: "local", Provider: "s3", S3: &authored.S3ObjectStoreDestination{
			Region: "us-east-1", Endpoint: "https://127.0.0.1:9000", Bucket: "synthetic", Prefix: "nvke", Addressing: "path",
			ExpectedBucketOwner: "123456789012"}}}
	})
	if err := AdmitLocalPlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(t.TempDir(), "cosign.key")
	if err := os.WriteFile(key, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(LocalSigningKeyVariable, key)
	t.Setenv("GITHUB_ACTIONS", "")
	executor := func(context.Context, *Plan, Node, string) error { return nil }
	for _, tc := range []struct {
		name    string
		options LocalRunOptions
		code    e.Code
	}{
		{"executor", LocalRunOptions{Publish: true, ObjectPublication: executor}, ""},
		{"no executor", LocalRunOptions{Publish: true}, e.CodeEngineCapability},
		{"build only", LocalRunOptions{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := admitLocalPublicationProfile(plan, tc.options)
			if runtime.GOOS != "linux" {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				return
			}
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, tc.code)
		})
	}
}

func TestLocalPublicationSignerUsesTheEphemeralKey(t *testing.T) {
	plan := localPublicationPlan(t)
	key := filepath.Join(t.TempDir(), "cosign.key")
	if err := os.WriteFile(key, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, key, private string
		code               e.Code
	}{
		// Signing reads the key and shares the profile's Linux gate; public-key
		// verification needs no key and runs on any host.
		{NodeSign, key, key, linux("")},
		{NodeAttestEvidence, key, key, linux("")},
		{NodePublish, "", "", ""},
		{NodeVerifyPublication, "", "", ""},
		{NodeSign, "", "", linux(e.CodeTrustPolicyMissing)},
		{NodeBuild, key, "", e.CodeEngineCapability},
	} {
		t.Run(tc.kind+"/"+tc.key, func(t *testing.T) {
			t.Setenv(LocalSigningKeyVariable, tc.key)
			t.Setenv("GITHUB_ACTIONS", "")
			var options sign.CosignOCIOptions
			err := configureLocalOCI(plan, Node{Kind: tc.kind}, &options)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if options.PrivateKeyPath != tc.private || options.KeyTrust == nil || options.KeyTrust.Identity != authored.LocalKeyIdentity ||
				string(options.KeyTrust.PublicKey) != plan.Environment.LocalPublication.PublicKey || !options.PlainHTTP {
				t.Fatalf("local signer options = %+v", options)
			}
		})
	}
	plan.Environment.LocalPublication = &authored.LocalPublication{Signer: authored.LocalSignerPrivateSigstore}
	assertFactoryErrorCode(t, configureLocalOCI(plan, Node{Kind: NodeVerifyPublication}, &sign.CosignOCIOptions{}), e.CodeEngineCapability)
}

// The direct-node path shares the profile's refusals: a sign operation inside
// GitHub Actions or off Linux never receives the key, and the builder stays
// local even with hosted run variables present.
func TestLocalPublicationDirectNodeSharesTheProfileRefusals(t *testing.T) {
	plan := localPublicationPlan(t)
	key := filepath.Join(t.TempDir(), "cosign.key")
	if err := os.WriteFile(key, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, artifacts := planIndex(plan)
	node := planNode(plan, NodeSign+"/release")
	t.Setenv(LocalSigningKeyVariable, key)
	for name, value := range map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com",
		"GITHUB_REPOSITORY": "example/repo", "GITHUB_WORKFLOW_REF": "example/repo/.github/workflows/hand.yml@refs/heads/main",
		"GITHUB_RUN_ID": "1", "GITHUB_RUN_ATTEMPT": "1"} {
		t.Setenv(name, value)
	}
	_, err := productionOCISigner(t.Context(), plan, node, artifacts)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	digest, err := plan.IdentityDigest()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	run, err := publicationRunContext(plan, digest, now, now)
	if err != nil {
		t.Fatal(err)
	}
	if run.BuilderID() != provenance.LocalBuilderID {
		t.Fatalf("profile builder = %q, want the local builder", run.BuilderID())
	}
	t.Setenv("GITHUB_ACTIONS", "")
	_, err = productionOCISigner(t.Context(), plan, node, artifacts)
	if code := linux(""); code != "" {
		assertFactoryErrorCode(t, err, code)
	} else if err != nil {
		t.Fatal(err)
	}
}

// A directly executed operation of a profile Plan needs its Run's start;
// without it, it is refused before any output.
func TestLocalPublicationExecuteNodeRequiresItsRun(t *testing.T) {
	plan := localPublicationPlan(t)
	for _, tc := range []struct {
		name, started string
		code          e.Code
	}{
		{"outside the Run", "", e.CodeEngineCapability},
		{"unparsed start", "yesterday", e.CodeUsage},
		// The zero instant parses but names no Run.
		{"zero start", time.Time{}.Format(time.RFC3339Nano), e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv(localRunStartedVariable, tc.started)
			err := ExecuteNode(t.Context(), plan, planNode(plan, "package/release").ID, io.Discard, io.Discard)
			assertFactoryErrorCode(t, err, tc.code)
			if _, statErr := os.Stat(".nvkr"); !os.IsNotExist(statErr) {
				t.Fatal("refused operation wrote output", statErr)
			}
		})
	}
}

// One executing local Run names one invocation wherever it is joined: each
// operation's run context, the release metadata, the relocated workspace Plan
// and the helper that runs a contained package operation.
func TestLocalRunInvocationJoinsTheWholeRun(t *testing.T) {
	plan := localPublicationPlan(t)
	// A Plan read from bytes is not an executing Run.
	_, err := LocalRunInvocation(plan)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	run := *plan
	run.localRun = time.Date(2026, 12, 4, 1, 2, 3, 456789000, time.UTC)
	executing := &run
	want, err := LocalRunInvocation(executing)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := executing.IdentityDigest()
	if err != nil {
		t.Fatal(err)
	}
	// Each operation names the Run-wide start, whatever its own start.
	operation, err := publicationRunContext(executing, digest, run.localRun.Add(time.Hour), run.localRun.Add(2*time.Hour))
	if err != nil || operation.InvocationID() != want {
		t.Fatalf("operation invocation = %v, %v; want %s", operation, err, want)
	}
	if got, err := publicationMetadataInvocation(executing, digest); err != nil || got != want {
		t.Fatalf("release metadata invocation = %q, %v; want %s", got, err, want)
	}
	if !PerOutputPublication(plan) {
		if got, err := publicationMetadataInvocation(plan, digest); err != nil || got != "" {
			t.Fatalf("aggregate metadata outside a local Run bound %q, %v", got, err)
		}
	}
	relocated, err := relocateFactoryPlan(executing, filepath.Join(".nvkr", "runs", "synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := LocalRunInvocation(relocated); err != nil || got != want {
		t.Fatalf("relocated invocation = %q, %v; want %s", got, err, want)
	}
	environment := utilityRunnerLocation{localRun: executing.localRun}.localRunEnvironment()
	if len(environment) != 2 || environment[0] != "-e" {
		t.Fatalf("helper environment = %q", environment)
	}
	name, value, _ := strings.Cut(environment[1], "=")
	helper, err := localRunFromEnvironment(plan, func(key string) string {
		if key == name {
			return value
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := LocalRunInvocation(helper); err != nil || got != want {
		t.Fatalf("helper invocation = %q, %v; want %s", got, err, want)
	}
	// Outside its Run no profile operation runs.
	_, err = localRunFromEnvironment(plan, func(string) string { return "" })
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
}

// The launcher of a contained local package hands the Run-wide start to its
// helper through the runtime, and only an executing local Run names one.
func TestLocalUtilityLaunchNamesTheRunStart(t *testing.T) {
	started := time.Date(2026, 12, 4, 1, 2, 3, 456789000, time.UTC)
	for _, tc := range []struct {
		name     string
		localRun time.Time
		want     string
	}{
		{"executing local Run", started, "-e\n" + localRunStartedVariable + "=" + started.Format(time.RFC3339Nano) + "\n"},
		{"no local Run", time.Time{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, node, calls := githubRunnerRuntimeFixture(t, "exit 0\n")
			plan.localRun = tc.localRun
			options := LocalRunOptions{Workspace: t.TempDir(), Runtime: plan.Environment.RuntimeBinary(), Stdout: io.Discard, Stderr: io.Discard}
			if err := launchLocalUtility(t.Context(), plan, node, options, map[string]string{node.Platform: "runner"}); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if strings.Contains(string(raw), localRunStartedVariable) {
					t.Fatalf("a Plan outside a local Run named a start:\n%s", raw)
				}
				return
			}
			if !strings.Contains(string(raw), tc.want) {
				t.Fatalf("runtime calls do not name the Run start %q:\n%s", tc.want, raw)
			}
		})
	}
}
