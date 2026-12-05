// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"regexp"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func localPublicationFixture(t *testing.T) Environment {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return Environment{APIVersion: EnvironmentAPIVersion, Kind: EnvironmentKind, Metadata: Metadata{Name: "local-publication"},
		UtilityPlatform: "linux/amd64", UtilityContainer: "golang@sha256:" + strings.Repeat("a", 64),
		Publication:      &Publication{RepositoryPrefix: "127.0.0.1:5000/local", Anonymous: true, PlainHTTP: true},
		Signing:          &Signing{Mode: "cosign", Identity: "^" + regexp.QuoteMeta(LocalKeyIdentity) + "$", Issuer: LocalKeyIssuer},
		LocalPublication: &LocalPublication{Signer: LocalSignerEphemeralKey, PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}}
}

func TestLocalPublicationEnvironmentAdmission(t *testing.T) {
	base := localPublicationFixture(t)
	sigstore := func(x *Environment) {
		x.LocalPublication = &LocalPublication{Signer: LocalSignerPrivateSigstore, TrustedRoot: "sha256:" + strings.Repeat("b", 64)}
		x.Signing.Identity, x.Signing.Issuer = "^"+regexp.QuoteMeta(LocalSigstoreIdentity)+"$", LocalSigstoreIssuer
	}
	keyless := func(x *Environment) {
		x.LocalPublication = &LocalPublication{Signer: LocalSignerPublicKeyless}
		x.Signing.Identity, x.Signing.Issuer = "^"+regexp.QuoteMeta("dev.user+nvkr@example.com")+"$", "https://github.com/login/oauth"
	}
	objectStore := func(endpoint string) func(*Environment) {
		return func(x *Environment) {
			x.APIVersion = EnvironmentObjectStoresAPIVersion
			x.Publication.ObjectStores = []ObjectStoreDestination{{Name: "local", Provider: "s3", S3: &S3ObjectStoreDestination{
				Region: "us-east-1", Endpoint: endpoint, Bucket: "synthetic", Prefix: "nvke", Addressing: "path",
				ExpectedBucketOwner: "123456789012"}}}
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*Environment)
		code e.Code
	}{
		{"ephemeral key", func(*Environment) {}, ""},
		{"private sigstore", sigstore, ""},
		{"public keyless", keyless, ""},
		{"IPv6 loopback registry", func(x *Environment) { x.Publication.RepositoryPrefix = "[::1]:5000/local" }, ""},
		{"loopback object store", objectStore("https://127.0.0.1:9000"), ""},
		{"unknown signer", func(x *Environment) { x.LocalPublication.Signer = "hosted" }, e.CodeEngineCapability},
		{"named loopback registry", func(x *Environment) { x.Publication.RepositoryPrefix = "localhost:5000/local" }, e.CodeEngineCapability},
		{"shared registry", func(x *Environment) { x.Publication.RepositoryPrefix = "ghcr.io/example/nvkr" }, e.CodeEngineCapability},
		{"unmatched bracket registry", func(x *Environment) { x.Publication.RepositoryPrefix = "127.0.0.1]/local" }, e.CodeEngineCapability},
		{"private network registry", func(x *Environment) { x.Publication.RepositoryPrefix = "10.0.0.1:5000/local" }, e.CodeEngineCapability},
		{"registry credential", func(x *Environment) {
			x.Publication.Anonymous, x.Publication.CredentialRef = false, "github:REGISTRY"
		}, e.CodeEngineCapability},
		{"object store workload role", func(x *Environment) {
			objectStore("https://127.0.0.1:9000")(x)
			x.Publication.ObjectStores[0].S3.RoleRef = "github:S3_PUBLISH_ROLE"
		}, e.CodeTrustPolicyMissing},
		{"object store owner reference", func(x *Environment) {
			objectStore("https://127.0.0.1:9000")(x)
			x.Publication.ObjectStores[0].S3.ExpectedBucketOwner, x.Publication.ObjectStores[0].S3.ExpectedBucketOwnerRef = "", "github:S3_BUCKET_OWNER"
		}, e.CodeTrustPolicyMissing},
		// The profile requires a literal loopback endpoint (ADR-18 §8).
		{"default object store endpoint", objectStore(""), e.CodeEngineCapability},
		{"remote object store", objectStore("https://s3.example.test"), e.CodeEngineCapability},
		{"named loopback object store", objectStore("https://localhost:9000"), e.CodeEngineCapability},
		{"GitHub bundle", func(x *Environment) { x.GitHubBundle = "local" }, e.CodeEngineCapability},
		{"GitHub runtime plan", func(x *Environment) { x.GitHubRuntimePlan = true }, e.CodeEngineCapability},
		{"GitHub partitions", func(x *Environment) { x.GitHubExecutionPartitions = true }, e.CodeEngineCapability},
		{"GitHub runtime source", func(x *Environment) { x.GitHubRuntimeSource = &GitHubRuntimeSource{} }, e.CodeEngineCapability},
		{"GitHub runtime sources", func(x *Environment) { x.GitHubRuntimeSources = []GitHubRuntimeSource{{}} }, e.CodeEngineCapability},
		{"GitHub development", func(x *Environment) { x.GitHubDevelopment = true }, e.CodeEngineCapability},
		{"GitHub ARC", func(x *Environment) { x.GitHubARC = "native-kvm-v1" }, e.CodeEngineCapability},
		{"GitHub dispatch branches", func(x *Environment) { x.GitHubDispatchBranches = []string{"main"} }, e.CodeEngineCapability},
		{"GitHub runners", func(x *Environment) { x.GitHubRunners = map[string]string{"linux/amd64": "ubuntu-24.04"} }, e.CodeEngineCapability},
		{"GitHub runs-on", func(x *Environment) { x.RunsOn = "ubuntu-latest" }, e.CodeEngineCapability},
		{"GitLab", func(x *Environment) { x.GitLab = &GitLab{} }, e.CodeEngineCapability},
		{"Tekton", func(x *Environment) { x.Tekton = &TektonExecution{} }, e.CodeEngineCapability},
		{"source access", func(x *Environment) {
			x.SourceAccess = map[string]SourceAccess{"https://example.test/source": {Mirror: "https://mirror.example.test/source", CredentialRef: "github:SOURCE"}}
		}, e.CodeEngineCapability},
		{"unsigned", func(x *Environment) { x.Signing = nil }, e.CodeEngineCapability},
		{"dry run", func(x *Environment) { x.Signing.Mode = "dry-run" }, e.CodeEngineCapability},
		{"unpublished", func(x *Environment) { x.Publication, x.Signing = nil, nil }, e.CodeEngineCapability},
		{"authored signer token", func(x *Environment) { x.Runtime.Variables = map[string]string{"SIGSTORE_ID_TOKEN": "synthetic"} }, e.CodeEngineCapability},
		{"authored registry password", func(x *Environment) { x.Runtime.Variables = map[string]string{"REGISTRY_PASSWORD": "synthetic"} }, e.CodeEngineCapability},
		{"authored GitHub token", func(x *Environment) { x.Runtime.Variables = map[string]string{"GITHUB_TOKEN": "synthetic"} }, e.CodeEngineCapability},
		{"authored trust override", func(x *Environment) { x.Runtime.Variables = map[string]string{"SSL_CERT_FILE": "/tmp/ca.pem"} }, e.CodeEngineCapability},
		{"authored setup", func(x *Environment) { x.Runtime.Setup = []string{"export COSIGN_PASSWORD=synthetic"} }, e.CodeEngineCapability},
		{"private key", func(x *Environment) {
			x.LocalPublication.PublicKey = "-----BEGIN PRIVATE KEY-----\nSYNTHETIC\n-----END PRIVATE KEY-----\n"
		}, e.CodeTrustPolicyMissing},
		{"key after extra text", func(x *Environment) {
			x.LocalPublication.PublicKey = "synthetic preamble\n" + base.LocalPublication.PublicKey
		}, e.CodeTrustPolicyMissing},
		{"key with PEM headers", func(x *Environment) {
			block, _ := pem.Decode([]byte(base.LocalPublication.PublicKey))
			block.Headers = map[string]string{"Comment": "synthetic"}
			x.LocalPublication.PublicKey = string(pem.EncodeToMemory(block))
		}, e.CodeTrustPolicyMissing},
		{"missing key", func(x *Environment) { x.LocalPublication.PublicKey = "" }, e.CodeTrustPolicyMissing},
		{"key with trusted root", func(x *Environment) { x.LocalPublication.TrustedRoot = "sha256:" + strings.Repeat("b", 64) }, e.CodeTrustPolicyMissing},
		{"key hosted identity", func(x *Environment) {
			x.Signing.Identity, x.Signing.Issuer = "^https://github.com/example/nvkr/.*$", "https://token.actions.githubusercontent.com"
		}, e.CodeTrustPolicyMissing},
		{"key broad identity", func(x *Environment) { x.Signing.Identity = ".*" }, e.CodeTrustPolicyMissing},
		{"key foreign issuer", func(x *Environment) { x.Signing.Issuer = LocalSigstoreIssuer }, e.CodeTrustPolicyMissing},
		{"sigstore missing root", func(x *Environment) { sigstore(x); x.LocalPublication.TrustedRoot = "" }, e.CodeTrustPolicyMissing},
		{"sigstore inexact root", func(x *Environment) { sigstore(x); x.LocalPublication.TrustedRoot = "sha256:B" }, e.CodeTrustPolicyMissing},
		{"sigstore with key", func(x *Environment) { sigstore(x); x.LocalPublication.PublicKey = base.LocalPublication.PublicKey }, e.CodeTrustPolicyMissing},
		{"sigstore key identity", func(x *Environment) {
			sigstore(x)
			x.Signing.Identity, x.Signing.Issuer = base.Signing.Identity, base.Signing.Issuer
		}, e.CodeTrustPolicyMissing},
		{"sigstore hosted issuer", func(x *Environment) { sigstore(x); x.Signing.Issuer = "https://token.actions.githubusercontent.com" }, e.CodeTrustPolicyMissing},
		{"keyless hosted issuer", func(x *Environment) { keyless(x); x.Signing.Issuer = "https://token.actions.githubusercontent.com" }, e.CodeTrustPolicyMissing},
		{"keyless workflow identity", func(x *Environment) {
			keyless(x)
			x.Signing.Identity = "^" + regexp.QuoteMeta("https://github.com/example/nvkr/.github/workflows/nvkr-run.yml@refs/heads/main") + "$"
		}, e.CodeTrustPolicyMissing},
		{"keyless pattern identity", func(x *Environment) { keyless(x); x.Signing.Identity = "^.*@example\\.com$" }, e.CodeTrustPolicyMissing},
		{"keyless unescaped identity", func(x *Environment) { keyless(x); x.Signing.Identity = "^dev.user@example.com$" }, e.CodeTrustPolicyMissing},
		{"keyless with key", func(x *Environment) { keyless(x); x.LocalPublication.PublicKey = base.LocalPublication.PublicKey }, e.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			environment := base.Clone()
			tc.edit(&environment)
			err := environment.Validate()
			if tc.code != "" {
				requireCode(t, err, tc.code)
				// Other validators share the capability code; the profile must own the refusal.
				if tc.code == e.CodeEngineCapability && !strings.Contains(err.Error(), "localPublication") {
					t.Fatalf("refusal did not come from the profile: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
	if base.LocalPublication.Signer != LocalSignerEphemeralKey || base.LocalPublication.TrustedRoot != "" {
		t.Fatal("cloning retained a mutable local publication alias")
	}
}

func TestLiteralLoopback(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true}, {"127.0.0.1:5000", true}, {"127.8.9.10:1", true}, {"[::1]", true}, {"[::1]:5000", true},
		{"localhost", false}, {"localhost:5000", false}, {"127.1:5000", false}, {"127.0.0.1:", false}, {"127.0.0.1:0", false},
		{"127.0.0.1:65536", false}, {"127.0.0.1:05000", false}, {"[::ffff:127.0.0.1]:5000", false}, {"[fe80::1%lo0]:5000", false},
		{"10.0.0.1:5000", false}, {"0.0.0.0:5000", false}, {"", false},
		{"127.0.0.1]", false}, {"127.0.0.1]:5000", false}, {"[::1", false}, {"::1]", false}, {"::1", false},
		{"[127.0.0.1]", false}, {"[127.0.0.1]:5000", false}, {"[[::1]]", false},
	} {
		if got := literalLoopback(tc.host); got != tc.want {
			t.Errorf("literalLoopback(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestLocalPublicationRegistryRefusalOmitsUserinfo(t *testing.T) {
	environment := localPublicationFixture(t)
	environment.Publication.RepositoryPrefix = "nvkr-user:synthetic-secret@127.0.0.1:5000/local"
	err := environment.Validate()
	requireCode(t, err, e.CodeEngineCapability)
	if strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatalf("registry refusal echoed authored userinfo: %v", err)
	}
}

// A profile boot destination serves anonymous readers from a literal loopback
// origin; bearer readers and other origins are refused before any work.
func TestLocalPublicationBootServing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		serving BootServing
		ok      bool
	}{
		{"anonymous loopback", BootServing{Profile: BootServingProfile, Origin: "https://127.0.0.1:9000", Prefix: "/boot", ReaderMode: "anonymous"}, true},
		{"bearer reader", BootServing{Profile: BootServingProfile, Origin: "https://127.0.0.1:9000", Prefix: "/boot", ReaderMode: "bearer", CredentialRef: "github:BOOT_READER"}, false},
		{"remote origin", BootServing{Profile: BootServingProfile, Origin: "https://boot.example.test", Prefix: "/boot", ReaderMode: "anonymous"}, false},
		{"named loopback origin", BootServing{Profile: BootServingProfile, Origin: "https://localhost:9000", Prefix: "/boot", ReaderMode: "anonymous"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := localPublicationFixture(t)
			serving := tc.serving
			x.Publication.ObjectStores = []ObjectStoreDestination{{Name: "boot", Mode: ObjectStoreBootMode, Provider: "s3", Serving: &serving,
				S3: &S3ObjectStoreDestination{Region: "us-east-1", Endpoint: "https://127.0.0.1:9000", Bucket: "synthetic", Prefix: "boot",
					Addressing: "path", ExpectedBucketOwner: "123456789012"}}}
			err := x.validateLocalPublication()
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
				t.Fatalf("want %s, got %v", e.CodeEngineCapability, err)
			}
		})
	}
}

// Disk evidence outside native ARC is admitted only in the test-only mock
// build; production builds keep refusing it under the local profile.
func TestDiskEvidenceOutsideARCIsMockOnly(t *testing.T) {
	x := localPublicationFixture(t)
	x.DiskEvidence = "build-provenance-v1"
	err := x.validateDiskEvidence()
	if localBootMockBuild {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
		t.Fatalf("production build admitted disk evidence outside native ARC: %v", err)
	}
}

// Outside native ARC no build can complete installed-package inspection, so
// the mode is refused at admission rather than at the disk's completion.
func TestInstalledPackageEvidenceNeedsNativeARC(t *testing.T) {
	for _, edit := range []func(*Environment){
		func(x *Environment) { x.DiskEvidence = "installed-packages-v1" },
		func(x *Environment) { x.DiskEvidenceOverrides = map[string]string{"disk": "installed-packages-v1"} },
		// Two refused overrides: the first in name order is reported on every run.
		func(x *Environment) {
			x.DiskEvidenceOverrides = map[string]string{"alpha": "installed-packages-v1", "beta": "bogus-v9"}
		},
	} {
		x := localPublicationFixture(t)
		edit(&x)
		var coded *e.Error
		err := x.validateDiskEvidence()
		if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
			t.Fatalf("installed-package evidence admitted outside native ARC: %v", err)
		}
		// The mock profile names the refused mode and its own build-provenance limit.
		if localBootMockBuild && (!strings.Contains(err.Error(), `"installed-packages-v1"`) || !strings.Contains(err.Error(), "build-provenance-v1 only")) {
			t.Fatalf("mock profile refusal does not name the mode and its limit: %v", err)
		}
		// With two refused overrides, the first in name order is the one named.
		if _, two := x.DiskEvidenceOverrides["alpha"]; two && localBootMockBuild && !strings.Contains(err.Error(), `override "alpha"`) {
			t.Fatalf("mock profile refusal does not name the first refused output: %v", err)
		}
		for range 50 {
			if again := x.validateDiskEvidence(); again.Error() != err.Error() {
				t.Fatalf("refusal changed between runs: %v then %v", err, again)
			}
		}
	}
}
