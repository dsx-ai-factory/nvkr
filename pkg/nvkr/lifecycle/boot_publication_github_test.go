// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"io"
	"net/http"
	"path/filepath"
	"runtime"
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
	plan := githubBootPhasePlan(t, "anonymous")
	for _, tc := range []struct {
		name string
		node string
		edit func(map[string]string)
		code e.Code
	}{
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
			err := runGitHubBootPhase(t.Context(), plan, tc.node, githubBootLookup(tc.edit), http.DefaultClient, io.Discard,
				func(factory.BootPublicationSources) (*Consumer, error) {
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
