// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

// githubBootPhasePlan recompiles the membership fixture for the example
// GitHub workflow identity and the requested serving reader.
func githubBootPhasePlan(t *testing.T, reader string) *factory.Plan {
	t.Helper()
	selection := definition.BootSelection{SchemaVersion: definition.BootSelectionSchemaVersion,
		Disks:   []definition.BootDisk{{Output: "disk", Platform: "linux/amd64"}},
		Imagers: []definition.BootImager{{Output: "imager", Member: "kubectl", Platform: "linux/amd64", Profile: "synthetic-v1"}}}
	destination := definition.ObjectStoreDestination{Name: "boot", Mode: definition.ObjectStoreBootMode, Provider: "s3",
		S3:      &definition.S3ObjectStoreDestination{Region: "us-east-1", Bucket: "synthetic-boot", Prefix: "boot", ExpectedBucketOwner: "123456789012", RoleRef: "github:BOOT_ROLE"},
		Serving: &definition.BootServing{Profile: definition.BootServingProfile, Origin: "https://boot.example.test", Prefix: "/boot", ReaderMode: reader}}
	if reader == "bearer" {
		destination.Serving.CredentialRef = "github:BOOT_READER"
	}
	base := compiledBootMembershipPlan(t, selection, destination)
	environment := base.Environment.Clone()
	environment.Signing.Identity = "^https://github.com/example/project/.github/workflows/build.yml@refs/heads/main$"
	stack, err := catalog.ApplyStack(base.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := factory.Compile(t.Context(), base.Definition, environment, stack, base.GeneratorVersion)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func githubBootLookup(edit func(map[string]string)) func(string) string {
	values := map[string]string{"GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "example/project",
		"GITHUB_WORKFLOW_REF": "example/project/.github/workflows/build.yml@refs/heads/main", "GITHUB_RUN_ID": "123", "GITHUB_RUN_ATTEMPT": "2",
		"NVKR_S3_ROLE_ARN": "arn:aws:iam::123456789012:role/synthetic-boot-writer", factory.BootReaderTokenEnv: "synthetic-reader-token"}
	if edit != nil {
		edit(values)
	}
	return func(name string) string { return values[name] }
}

func TestGitHubBootPhaseAdmitsAccessBeforeWork(t *testing.T) {
	plans := map[string]*factory.Plan{"anonymous": githubBootPhasePlan(t, "anonymous"), "bearer": githubBootPhasePlan(t, "bearer")}
	for _, tc := range []struct {
		name   string
		node   string
		reader string
		edit   func(map[string]string)
		code   e.Code
	}{
		{name: "empty bearer reader", node: "publish-boot/boot", reader: "bearer", edit: func(v map[string]string) {
			delete(v, factory.BootReaderTokenEnv)
		}, code: e.CodeTrustPolicyMissing},
		{name: "foreign workflow", node: "prepare-boot/boot", edit: func(v map[string]string) {
			v["GITHUB_WORKFLOW_REF"] = "example/other/.github/workflows/x.yml@refs/heads/main"
		}, code: e.CodeUntrustedSigner},
		{name: "missing run", node: "publish-boot/boot", edit: func(v map[string]string) { delete(v, "GITHUB_RUN_ID") }, code: e.CodeProvenanceMissing},
		{name: "missing writer role", node: "prepare-boot/boot", edit: func(v map[string]string) { delete(v, "NVKR_S3_ROLE_ARN") }, code: e.CodeTrustPolicyMissing},
		{name: "missing carriers", node: "publish-boot/boot", code: e.CodePipelineDrift},
		{name: "not a phase", node: "sign/release", code: e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			plan := plans["anonymous"]
			if tc.reader != "" {
				plan = plans[tc.reader]
			}
			err := runGitHubBootPhase(t.Context(), plan, tc.node, githubBootLookup(tc.edit), http.DefaultClient, io.Discard,
				func(factory.BootPublicationSources) (bootPhasePublisher, error) {
					t.Fatal("unadmitted phase constructed its publisher")
					return nil, nil
				})
			requireBootPolicyCode(t, err, tc.code)
		})
	}
}

func TestBootPhaseAccessBindsOnlyItsDestinationReader(t *testing.T) {
	for _, reader := range []string{"anonymous", "bearer"} {
		t.Run(reader, func(t *testing.T) {
			plan := githubBootPhasePlan(t, reader)
			request, _, err := factory.BootPhaseForNode(plan, "publish-boot/boot")
			if err != nil {
				t.Fatal(err)
			}
			access, err := admitBootPhaseAccess(plan, request.Destination, githubBootLookup(nil), http.DefaultClient)
			if err != nil {
				t.Fatal(err)
			}
			want := delivery.BootReaderCredential{}
			if reader == "bearer" {
				want = delivery.BootReaderCredential{Ref: "github:BOOT_READER", Bearer: "synthetic-reader-token"}
			}
			s3 := request.Destination.S3
			if access.reader != want || access.invocation != objectOriginInvocation("2") || access.store.Bucket != s3.Bucket ||
				access.store.Prefix != s3.Prefix || access.store.RoleARN == "" || access.store.TokenSource == nil || access.store.Credentials != nil {
				t.Fatal("phase access differs from its destination, invocation or fresh workload session")
			}
		})
	}
}

func TestBootPhaseAccessResolvesExpectedBucketOwner(t *testing.T) {
	plan := githubBootPhasePlan(t, "anonymous")
	request, _, err := factory.BootPhaseForNode(plan, "publish-boot/boot")
	if err != nil {
		t.Fatal(err)
	}
	const synthetic = "210987654321"
	for _, tc := range []struct {
		name      string
		reference string
		value     string
		want      string
		code      e.Code
	}{
		{name: "literal ignores a stray variable", value: "999999999999", want: "123456789012"},
		{name: "reference", reference: "github:BOOT_OWNER", value: synthetic, want: synthetic},
		{name: "reference unset", reference: "github:BOOT_OWNER", code: e.CodeTrustPolicyMissing},
		{name: "reference short", reference: "github:BOOT_OWNER", value: "12345678901", code: e.CodeTrustPolicyMissing},
		{name: "reference long", reference: "github:BOOT_OWNER", value: "1234567890123", code: e.CodeTrustPolicyMissing},
		{name: "reference not digits", reference: "github:BOOT_OWNER", value: "12345678901x", code: e.CodeTrustPolicyMissing},
		{name: "reference padded", reference: "github:BOOT_OWNER", value: " 21098765432", code: e.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			destination := request.Destination
			s3 := *destination.S3
			if tc.reference != "" {
				s3.ExpectedBucketOwner, s3.ExpectedBucketOwnerRef = "", tc.reference
			}
			destination.S3 = &s3
			access, err := admitBootPhaseAccess(plan, destination, githubBootLookup(func(v map[string]string) {
				if tc.value != "" {
					v[factory.ObjectBucketOwnerEnv] = tc.value
				}
			}), http.DefaultClient)
			if tc.code != "" {
				requireBootPolicyCode(t, err, tc.code)
				if err != nil && tc.value != "" && strings.Contains(err.Error(), tc.value) {
					t.Fatal("refusal echoed the owner variable")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if access.store.ExpectedBucketOwner != tc.want {
				t.Fatal("phase access asserts the wrong bucket owner")
			}
		})
	}
}

func TestBootPhaseRecordNeverReplaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "records", "boot.json")
	if err := writeBootPhaseRecord(path, delivery.StoredObject{VersionID: "v1"}); err != nil {
		t.Fatal(err)
	}
	requireBootPolicyCode(t, writeBootPhaseRecord(path, delivery.StoredObject{VersionID: "v2"}), e.CodeImmutableViolation)
}

func TestGitHubObjectHostAdmission(t *testing.T) {
	hosted := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com"}
	for _, tc := range []struct {
		name   string
		values map[string]string
		ok     bool
	}{
		{name: "hosted", values: hosted, ok: runtime.GOOS == "linux"},
		{name: "not actions", values: map[string]string{"GITHUB_SERVER_URL": "https://github.com"}},
		{name: "enterprise server", values: map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.example.test"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := admitGitHubObjectHost(func(name string) string { return tc.values[name] })
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			requireBootPolicyCode(t, err, e.CodeEngineCapability)
		})
	}
}

// fakeBootPhasePublisher records each phase call and returns synthetic
// lifecycle results; it stands in for authentication, S3 and HTTPS work.
type fakeBootPhasePublisher struct {
	t         *testing.T
	prepared  PreparedBootDescription
	got       *PreparedBootDescription
	verify    BootVerification
	inventory delivery.StoredObject
	// publishErr, when set, is returned by the final phase instead of a receipt.
	publishErr error
}

func (f *fakeBootPhasePublisher) WithPreparedBootAssets(_ context.Context, expectation *BootInputExpectation, destination string,
	references map[string]string, invocation string, policy VerificationPolicy, _ delivery.S3ObjectStoreOptions,
	_ delivery.BootReaderCredential, use func(context.Context, *PreparedBootAssets) error,
) (PreparedBootDescription, error) {
	if expectation == nil || destination != "boot" || len(references) != 2 || invocation != objectOriginInvocation("2") || use == nil ||
		policy.Scope != ScopeSelectedBootArtifacts || policy.MinimumDiskEvidence != DiskEvidenceBuildProvenance {
		f.t.Fatal("preparation received inputs other than its admitted phase")
	}
	return f.prepared, nil
}

func (f *fakeBootPhasePublisher) PublishBootSelection(_ context.Context, prepared PreparedBootDescription, options BootVerification,
	_ delivery.S3ObjectStoreOptions, _ delivery.BootReaderCredential,
) (*SelectedBootReceipt, error) {
	f.got, f.verify = &prepared, options
	if f.publishErr != nil {
		return nil, f.publishErr
	}
	return &SelectedBootReceipt{issued: true, description: SelectedBootDescription{Destination: prepared.Destination, Inventory: f.inventory}}, nil
}

func TestBootPhasesRoundTripRecordsIntoRunLocator(t *testing.T) {
	plan := githubBootPhasePlan(t, "bearer")
	artifacts := map[string]factory.Artifact{}
	for _, artifact := range plan.Graph.Artifacts {
		artifacts[artifact.ID] = artifact
	}
	root := plan.Targets["release"].Ref + "@sha256:" + strings.Repeat("b", 64)
	sum := strings.Repeat("c", 64)
	fake := &fakeBootPhasePublisher{t: t, inventory: delivery.StoredObject{Object: delivery.Object{
		Key: "boot-publications/" + strings.Repeat("b", 64) + "/" + sum + ".json", SHA256: "sha256:" + sum, MediaType: "application/json", Size: 321}, VersionID: "v7"}}
	phase := func(node string) (delivery.BootPhaseRequest, bool, bootPhaseAccess) {
		request, final, err := factory.BootPhaseForNode(plan, node)
		if err != nil {
			t.Fatal(err)
		}
		access, err := admitBootPhaseAccess(plan, request.Destination, githubBootLookup(nil), http.DefaultClient)
		if err != nil {
			t.Fatal(err)
		}
		return request, final, access
	}
	request, final, access := phase("prepare-boot/boot")
	fake.prepared = PreparedBootDescription{DefinitionDigest: plan.DefinitionDigest, EnvironmentDigest: plan.EnvironmentDigest, PlanDigest: "sha256:" + strings.Repeat("d", 64),
		PolicyDigest: "sha256:" + strings.Repeat("e", 64), Invocation: access.invocation, Selection: request.Selection, Destination: request.Destination,
		Assets: []PreparedBootAsset{{BootStoredAsset: delivery.BootStoredAsset{Binding: delivery.BootAssetBinding{Output: "disk", Kind: "disk-image", Platform: "linux/amd64"},
			Object: delivery.StoredObject{Object: delivery.Object{Key: "blobs/sha256/" + sum, SHA256: "sha256:" + sum, Size: 9}, ETag: `"strong"`}, URL: "https://boot.example.test/boot/blobs/sha256/" + sum},
			PreparedInvocation: access.invocation, SignedInvocation: access.invocation}}}
	signing := factory.BootPublicationSources{}
	signing.Signing.Identity, signing.Signing.Issuer = plan.Environment.Signing.Identity, plan.Environment.Signing.Issuer
	prepare := signing
	prepare.Outputs = map[string]string{"disk": "x", "imager": "y"}
	prepare.Record = artifacts["boot-preparation/boot"].Path
	if err := executeBootPhase(t.Context(), plan, request, final, access, prepare, fake, io.Discard); err != nil {
		t.Fatal(err)
	}
	// The next job receives that record only as transported carrier bytes.
	raw, err := os.ReadFile(prepare.Record)
	if err != nil {
		t.Fatal(err)
	}
	request, final, access = phase("publish-boot/boot")
	publish := signing
	publish.Release, publish.Invocation, publish.Preparation = root, objectOriginInvocation("1"), raw
	publish.Record = artifacts["object-publication/boot"].Path
	if err := executeBootPhase(t.Context(), plan, request, final, access, publish, fake, io.Discard); err != nil {
		t.Fatal(err)
	}
	if fake.got == nil || !reflect.DeepEqual(*fake.got, fake.prepared) || fake.verify.Reference != root ||
		fake.verify.Invocation != objectOriginInvocation("1") || fake.verify.Destination != "boot" || fake.verify.Expectation == nil {
		t.Fatal("final phase did not receive the exact preliminary description and aggregate expectation")
	}
	if err := os.MkdirAll(filepath.Dir(artifacts["publication/release"].Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifacts["publication/release"].Path, []byte(root+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	locators, err := factory.HostedBootInventories(t.Context(), filepath.Join(".nvkr", "factory"), plan)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(Run{BootInventories: locators})
	if err != nil {
		t.Fatal(err)
	}
	want := `"bootInventories":[{"destination":"boot","key":"` + fake.inventory.Key + `","sha256":"sha256:` + sum + `","mediaType":"application/json","size":321,"versionId":"v7"}]`
	if !strings.Contains(string(encoded), want) {
		t.Fatalf("Run locator shape = %s", encoded)
	}
	// Finalization's locator step on a completed v6 Run, persisted and inspected.
	// The observed outputs are synthetic: no local fixture authenticates a hosted release.
	pending, err := PrepareRun(plan.Definition, plan.Environment, plan, testRun().Attempt)
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(inspectionDirectory(t), "lifecycle.json")
	complete := inspectionCompleteRun(t)
	complete.SchemaVersion = BootRunSchemaVersion
	written, err := bindBootInventories(t.Context(), record, filepath.Join(".nvkr", "factory"), plan, pending, complete)
	if err != nil || !reflect.DeepEqual(written.BootInventories, locators) {
		t.Fatal("finalization did not assign the restored locators", err)
	}
	if err := writeRunRecord(t.Context(), record, written); err != nil {
		t.Fatal(err)
	}
	if view, err := InspectRun(t.Context(), record); err != nil || view.Status != RunComplete {
		t.Fatal("written selective Run is not inspectable as complete", err)
	}
	// Inspection omits locators, so compare the persisted ones exactly.
	persisted, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		BootInventories []factory.BootInventoryLocator `json:"bootInventories"`
	}
	if err := json.Unmarshal(persisted, &stored); err != nil || !reflect.DeepEqual(stored.BootInventories, locators) {
		t.Fatalf("persisted locators = %+v, want %+v (%v)", stored.BootInventories, locators, err)
	}
	if err := os.Rename(publish.Record, publish.Record+".aside"); err != nil {
		t.Fatal(err)
	}
	record = filepath.Join(inspectionDirectory(t), "lifecycle.json")
	failed, err := bindBootInventories(t.Context(), record, filepath.Join(".nvkr", "factory"), plan, pending, inspectionCompleteRun(t))
	requireBootPolicyCode(t, err, e.CodeProvenanceMissing)
	if view, inspectErr := InspectRun(t.Context(), record); inspectErr != nil || view.Status != RunFailed || failed.BootInventories != nil {
		t.Fatal("missing completion carrier did not record a failed Run without locators", inspectErr)
	}
	if err := os.Rename(publish.Record+".aside", publish.Record); err != nil {
		t.Fatal(err)
	}
	tampered := publish
	tampered.Preparation = append(slices.Clone(raw[:len(raw)-1]), []byte(`,"extra":1}`)...)
	tampered.Record = filepath.Join(t.TempDir(), "unused.json")
	requireBootPolicyCode(t, executeBootPhase(t.Context(), plan, request, final, access, tampered, fake, io.Discard), e.CodeVerifyFailed)
	// Access is attempt 2: a later attempt or another run's aggregate never reaches publication.
	for _, invocation := range []string{objectOriginInvocation("3"), "https://github.com/example/project/actions/runs/124/attempts/1"} {
		fake.got = nil
		other := publish
		other.Invocation, other.Record = invocation, filepath.Join(t.TempDir(), "unused.json")
		requireBootPolicyCode(t, executeBootPhase(t.Context(), plan, request, final, access, other, fake, io.Discard), e.CodeVerifyFailed)
		if fake.got != nil {
			t.Fatalf("aggregate invocation %s reached publication", invocation)
		}
	}
	// A failed inventory commit reports its exact attempt, observed pin or not,
	// returns the original error and writes no completion record.
	cause := e.New(e.CodeUnavailable, "synthetic inventory commit failure")
	for _, tc := range []struct {
		name string
		pin  func(*delivery.StoredObject)
		want string
	}{
		{name: "observed version", pin: func(o *delivery.StoredObject) { o.VersionID = "v9" }, want: `versionId="v9" etag=""`},
		{name: "observed etag", pin: func(o *delivery.StoredObject) { o.VersionID, o.ETag = "", `"strong"` }, want: `versionId="" etag="\"strong\""`},
		{name: "unobserved", pin: func(o *delivery.StoredObject) { o.VersionID = "" }, want: `versionId="" etag=""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempt := fake.inventory
			tc.pin(&attempt)
			fake.publishErr = &delivery.BootInventoryError{Attempt: attempt, Err: cause}
			defer func() { fake.publishErr = nil }()
			failing := publish
			failing.Record = filepath.Join(t.TempDir(), "completion.json")
			var stdout strings.Builder
			err := executeBootPhase(t.Context(), plan, request, final, access, failing, fake, &stdout)
			if !errors.Is(err, cause) {
				t.Fatalf("final phase did not return the original failure: %v", err)
			}
			line := stdout.String()
			for _, part := range []string{attempt.Key, "sha256=" + attempt.SHA256, "size=321", tc.want} {
				if !strings.Contains(line, part) {
					t.Fatalf("attempt diagnostic %q omits %q", line, part)
				}
			}
			if _, err := os.Stat(failing.Record); !os.IsNotExist(err) {
				t.Fatal("failed final phase wrote a completion record", err)
			}
		})
	}
}

func TestObjectPublicationDispatchesSelectivePhasesFirst(t *testing.T) {
	plan := githubBootPhasePlan(t, "anonymous")
	original := githubBootPublication
	t.Cleanup(func() { githubBootPublication = original })
	for _, tc := range []struct {
		node  string
		phase bool
	}{{"prepare-boot/boot", true}, {"publish-boot/boot", true}, {"sign/release", false}} {
		t.Run(tc.node, func(t *testing.T) {
			called := false
			githubBootPublication = func(_ context.Context, got *factory.Plan, node, version string, _ factory.GitHubStepOptions) error {
				called = true
				if got != plan || node != tc.node || version != plan.GeneratorVersion {
					t.Fatal("dispatch changed the frozen phase operation")
				}
				return e.New(e.CodeUnavailable, "synthetic phase failure")
			}
			err := ExecuteGitHubObjectPublication(t.Context(), plan, tc.node, plan.GeneratorVersion, factory.GitHubStepOptions{Stdout: io.Discard, Stderr: io.Discard})
			if called != tc.phase {
				t.Fatal("selective phase dispatch differs from the compiled phases")
			}
			if tc.phase {
				requireBootPolicyCode(t, err, e.CodeUnavailable)
			} else if err == nil {
				t.Fatal("non-object node entered the object publisher")
			}
		})
	}
}

func TestBootRunMajorCarriesOnlyCompleteLocators(t *testing.T) {
	plan := githubBootPhasePlan(t, "anonymous")
	run, err := PrepareRun(plan.Definition, plan.Environment, plan, "attempt-1")
	if err != nil {
		t.Fatal(err)
	}
	if run.SchemaVersion != BootRunSchemaVersion {
		t.Fatalf("selective boot Run schema = %q", run.SchemaVersion)
	}
	if err := validateRun(run); err != nil {
		t.Fatal(err)
	}
	sum := strings.Repeat("c", 64)
	valid := factory.BootInventoryLocator{Destination: "boot", Key: "boot-publications/" + strings.Repeat("b", 64) + "/" + sum + ".json",
		SHA256: "sha256:" + sum, MediaType: "application/json", Size: 321, VersionID: "v7"}
	second := valid
	second.Destination = "mirror"
	for _, tc := range []struct {
		name     string
		schema   string
		status   string
		locators []factory.BootInventoryLocator
		ok       bool
	}{
		{name: "complete", schema: BootRunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{valid, second}, ok: true},
		{name: "pending", schema: BootRunSchemaVersion, status: RunPending, ok: true},
		{name: "pending with locator", schema: BootRunSchemaVersion, status: RunPending, locators: []factory.BootInventoryLocator{valid}},
		{name: "failed with locator", schema: BootRunSchemaVersion, status: RunFailed, locators: []factory.BootInventoryLocator{valid}},
		{name: "complete without locator", schema: BootRunSchemaVersion, status: RunComplete},
		{name: "plain major with locator", schema: RunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{valid}},
		{name: "composite major with locator", schema: CompositeRunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{valid}},
		{name: "unsorted", schema: BootRunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{second, valid}},
		{name: "duplicate", schema: BootRunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{valid, valid}},
		{name: "unpinned", schema: BootRunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{{
			Destination: valid.Destination, Key: valid.Key, SHA256: valid.SHA256, MediaType: valid.MediaType, Size: valid.Size}}},
		{name: "oversized", schema: BootRunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{{
			Destination: valid.Destination, Key: valid.Key, SHA256: valid.SHA256, MediaType: valid.MediaType,
			Size: delivery.MaxBootInventoryBytes + 1, VersionID: valid.VersionID}}},
		{name: "weak etag only", schema: BootRunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{{
			Destination: valid.Destination, Key: valid.Key, SHA256: valid.SHA256, MediaType: valid.MediaType, Size: valid.Size, ETag: `W/"x"`}}},
		{name: "key not content-addressed", schema: BootRunSchemaVersion, status: RunComplete, locators: []factory.BootInventoryLocator{{
			Destination: valid.Destination, Key: strings.Replace(valid.Key, sum, strings.Repeat("d", 64), 1), SHA256: valid.SHA256,
			MediaType: valid.MediaType, Size: valid.Size, VersionID: valid.VersionID}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := *run
			candidate.SchemaVersion, candidate.Status, candidate.BootInventories = tc.schema, tc.status, tc.locators
			err := validateRunBootInventories(&candidate)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			requireBootPolicyCode(t, err, e.CodeVerifyFailed)
		})
	}
	complete := *run
	complete.BootInventories = []factory.BootInventoryLocator{valid}
	if failed := failedRun(&complete, e.New(e.CodeVerifyFailed, "synthetic")); failed.BootInventories != nil {
		t.Fatal("failed Run retained boot inventory locators")
	}
}
