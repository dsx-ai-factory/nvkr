// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/signkey"
	"github.com/google/go-containerregistry/pkg/name"
)

// Local publication signer selections (ADR-18 §8). Each fixes the signing
// identity and issuer so a local signature can never name a hosted workflow.
const (
	LocalSignerEphemeralKey    = "ephemeral-key"
	LocalSignerPrivateSigstore = "private-sigstore"
	LocalSignerPublicKeyless   = "public-keyless"

	// LocalKeyIdentity is the fixed key identity of the ephemeral-key signer.
	LocalKeyIdentity = "https://nvkr.dev/signers/local-ephemeral-key/v1"
	// LocalKeyIssuer is the fixed issuer label of the ephemeral-key signer.
	LocalKeyIssuer = "https://nvkr.dev/local"
	// LocalSigstoreIdentity is the ServiceAccount the private Sigstore harness signs as.
	LocalSigstoreIdentity = "https://kubernetes.io/namespaces/nvkr-local-publication/serviceaccounts/nvkr-local-signer"
	// LocalSigstoreIssuer is the in-cluster ServiceAccount token issuer of the harness.
	LocalSigstoreIssuer = "https://kubernetes.default.svc.cluster.local"
)

// localPublicKeylessIssuers are the public-good interactive sign-in issuers. The
// hosted workflow issuer is deliberately absent.
var localPublicKeylessIssuers = []string{
	"https://accounts.google.com",
	"https://github.com/login/oauth",
	"https://login.microsoftonline.com",
}

// LocalPublication selects real publication, signing and verification from a
// local Run against loopback services (ADR-18 §8, ADR-20). It is a transport and
// trust selection only: private keys and identity tokens are runtime inputs and
// never part of the Environment or Plan.
type LocalPublication struct {
	Signer string `json:"signer"`
	// PublicKey is the ephemeral-key signer's P-256 PKIX PEM public half.
	PublicKey string `json:"publicKey,omitempty"`
	// TrustedRoot binds the private Sigstore trusted_root.json bytes by digest.
	TrustedRoot string `json:"trustedRoot,omitempty"`
}

func (environment Environment) validateLocalPublication() error {
	profile := environment.LocalPublication
	if profile == nil {
		return nil
	}
	if environment.Tekton != nil || environment.GitLab != nil || len(environment.SourceAccess) != 0 ||
		environment.GitHubBundle != "" || environment.GitHubRuntimePlan || environment.GitHubExecutionPartitions ||
		environment.GitHubRuntimeSource != nil || len(environment.GitHubRuntimeSources) != 0 || environment.GitHubDevelopment ||
		environment.GitHubARC != "" || len(environment.GitHubDispatchBranches) != 0 || len(environment.GitHubRunners) != 0 ||
		environment.RunsOn != "" {
		return e.New(e.CodeEngineCapability, "localPublication is local execution only and cannot select GitHub, GitLab, Tekton or source-access settings")
	}
	publication, signing := environment.Publication, environment.Signing
	if publication == nil || signing == nil || signing.Mode != "cosign" {
		return e.New(e.CodeEngineCapability, "localPublication requires publication with cosign signing")
	}
	repository, err := name.NewRepository(publication.RepositoryPrefix, name.StrictValidation)
	if err != nil || !literalLoopback(repository.RegistryStr()) {
		// The authored prefix may carry userinfo, so the refusal never echoes it.
		return e.New(e.CodeEngineCapability, "localPublication publication.repositoryPrefix requires a literal loopback registry")
	}
	if !publication.Anonymous || publication.CredentialRef != "" {
		return e.New(e.CodeEngineCapability, "localPublication requires anonymous loopback registry access")
	}
	for _, destination := range publication.ObjectStores {
		if destination.S3 == nil {
			continue // destination admission owns the missing provider block
		}
		endpoint, err := url.Parse(destination.S3.Endpoint)
		if destination.S3.Endpoint == "" || err != nil || !literalLoopback(endpoint.Host) {
			return e.New(e.CodeEngineCapability, "localPublication object store %q requires a literal loopback endpoint", destination.Name)
		}
		// A local boot destination serves anonymous readers from a loopback origin;
		// no reader secret exists outside a generated GitHub job.
		if serving := destination.Serving; serving != nil {
			origin, err := url.Parse(serving.Origin)
			if serving.ReaderMode != "anonymous" || err != nil || !literalLoopback(origin.Host) {
				return e.New(e.CodeEngineCapability, "localPublication boot destination %q requires anonymous serving from a literal loopback origin", destination.Name)
			}
		}
	}
	// Only generated engines read these fields, and none admits the profile; refusing them keeps
	// keys and tokens out of the Environment and Plan.
	if len(environment.Runtime.Setup) != 0 || len(environment.Runtime.Variables) != 0 {
		return e.New(e.CodeEngineCapability, "localPublication does not admit runtime setup or variables; signer and object-store credentials are runtime inputs")
	}
	identity, issuers := "", []string(nil)
	switch profile.Signer {
	case LocalSignerEphemeralKey:
		if profile.TrustedRoot != "" {
			return e.New(e.CodeTrustPolicyMissing, "localPublication ephemeral-key signer cannot select a trusted root")
		}
		if _, err := signkey.NormalizePublicKey([]byte(profile.PublicKey)); err != nil {
			return err
		}
		identity, issuers = LocalKeyIdentity, []string{LocalKeyIssuer}
	case LocalSignerPrivateSigstore:
		if profile.PublicKey != "" || !canonical.IsDigest(profile.TrustedRoot) {
			return e.New(e.CodeTrustPolicyMissing, "localPublication private-sigstore signer requires only a sha256 trusted root digest")
		}
		identity, issuers = LocalSigstoreIdentity, []string{LocalSigstoreIssuer}
	case LocalSignerPublicKeyless:
		if profile.PublicKey != "" || profile.TrustedRoot != "" {
			return e.New(e.CodeTrustPolicyMissing, "localPublication public-keyless signer uses public-good trust only")
		}
		identity, issuers = publicKeylessEmail(signing.Identity), localPublicKeylessIssuers
		if identity == "" {
			return e.New(e.CodeTrustPolicyMissing, "localPublication public-keyless signer requires an exact developer email identity")
		}
	default:
		return e.New(e.CodeEngineCapability, "localPublication signer %q is unsupported", profile.Signer)
	}
	if signing.Identity != "^"+regexp.QuoteMeta(identity)+"$" || !slices.Contains(issuers, signing.Issuer) {
		return e.New(e.CodeTrustPolicyMissing, "localPublication %s signer requires its fixed signing identity and issuer", profile.Signer)
	}
	return nil
}

// literalLoopback admits an IP-literal loopback host with an optional port; a
// name such as localhost resolves outside admission and is refused. Brackets
// must be matched and enclose exactly an IPv6 address.
func literalLoopback(hostport string) bool {
	host, bracketed := hostport, false
	if split, port, err := net.SplitHostPort(hostport); err == nil {
		if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
			return false
		}
		host, bracketed = split, strings.HasPrefix(hostport, "[")
	} else if inner, ok := strings.CutPrefix(hostport, "["); ok {
		if host, ok = strings.CutSuffix(inner, "]"); !ok {
			return false
		}
		bracketed = true
	}
	address, err := netip.ParseAddr(host)
	return err == nil && address.IsLoopback() && address.Zone() == "" && !address.Is4In6() && address.String() == host &&
		bracketed == address.Is6()
}

// publicKeylessEmail returns the exact email an anchored literal identity names.
func publicKeylessEmail(identity string) string {
	literal := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(identity, "^"), "$"), `\`, "")
	address, err := mail.ParseAddress(literal)
	if err != nil || address.Name != "" || address.Address != literal {
		return ""
	}
	return literal
}
