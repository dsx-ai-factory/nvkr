// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cistore

import (
	"context"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
)

// PublicationOptions describes the selected credential and visibility policy.
// It is not proof of package grants: GitHub authenticates package identity,
// association and visibility; it does not prove Actions roles or inheritance.
type PublicationOptions struct {
	Options
	PlatformToken       bool
	AllowPublicPackages bool
}

// AdmitPublication checks every destination before payload writes. The platform
// token profile can seed missing packages for a private/internal publishing
// repository. Only fixed metadata is written before visibility and access policy
// admission.
func AdmitPublication(ctx context.Context, sourceRepository string, repositories []string, opts PublicationOptions) error {
	return newBackend().admitPublication(ctx, sourceRepository, repositories, opts)
}

func (b *backend) admitPrivatePublication(ctx context.Context, sourceRepository string, repositories []string, opts Options) error {
	return b.admitPublication(ctx, sourceRepository, repositories, PublicationOptions{Options: opts})
}

func (b *backend) admitPublication(ctx context.Context, sourceRepository string, repositories []string, opts PublicationOptions) error {
	ctx, cancel, credentials, err := admitSource(ctx, sourceRepository, opts.Options)
	if err != nil {
		return err
	}
	defer cancel()
	opts.Options = credentials
	if opts.PlatformToken {
		if err := validatePlatformTokenPair(opts.Options); err != nil {
			return err
		}
	}
	if len(repositories) == 0 || len(repositories) > 512 {
		return e.New(e.CodeUsage, "publication requires a bounded nonempty exact package set")
	}
	ordered := slices.Clone(repositories)
	slices.Sort(ordered)
	parsed := make([]name.Repository, 0, len(ordered))
	owner := strings.ToLower(strings.Split(sourceRepository, "/")[0])
	for i, repository := range ordered {
		ref, err := name.NewRepository(repository, name.StrictValidation)
		if err != nil || ref.RegistryStr() != "ghcr.io" || ref.Name() != repository || !safePath(ref.RepositoryStr()) || !strings.HasPrefix(ref.RepositoryStr(), owner+"/") || (i > 0 && ordered[i-1] == repository) {
			return e.New(e.CodeUsage, "publication requires unique canonical GHCR packages in the authenticated source owner namespace")
		}
		parsed = append(parsed, ref)
		if opts.PlatformToken && !strings.HasPrefix(ref.RepositoryStr(), strings.ToLower(sourceRepository)+"/") {
			return e.New(e.CodeUsage, "platform-token publication requires the source repository's GHCR namespace")
		}
	}
	source, err := b.source(ctx, sourceRepository, opts.Options)
	if err != nil {
		return err
	}
	missing := []name.Repository{}
	// Inspect the whole set before any metadata seed. One inadmissible
	// package prevents all writes even when an earlier package is missing.
	for _, ref := range parsed {
		packageName := strings.TrimPrefix(ref.RepositoryStr(), owner+"/")
		exists, err := b.checkPublicationPackage(ctx, packageName, source, opts)
		if err != nil {
			return err
		}
		if !exists {
			missing = append(missing, ref)
		}
	}
	seedPolicy := unlinkedSeed
	if opts.PlatformToken {
		seedPolicy = platformTokenSeed
	}
	for _, ref := range missing {
		if err := b.ensurePrivatePackage(ctx, ref, source, opts.Options, seedPolicy); err != nil {
			return err
		}
	}
	// Seeding may take time; every exact package must still pass before return.
	if opts.PlatformToken && len(missing) < len(parsed) {
		current, err := b.source(ctx, sourceRepository, opts.Options)
		if err != nil {
			return err
		}
		if source.ID == 0 || current.ID != source.ID {
			return e.New(e.CodeTrustPolicyMissing, "platform-token publishing repository identity changed during admission")
		}
		source = current
	}
	for _, ref := range parsed {
		packageName := strings.TrimPrefix(ref.RepositoryStr(), owner+"/")
		var exists bool
		var err error
		if opts.PlatformToken && slices.Contains(missing, ref) {
			// Public opt-in never relaxes a newly seeded package's policy.
			exists, err = b.checkSeedPrivacy(ctx, packageName, source, opts.Options, platformTokenSeed)
		} else {
			exists, err = b.checkPublicationPackage(ctx, packageName, source, opts)
		}
		if err != nil {
			return err
		} else if !exists {
			return e.New(e.CodeTrustPolicyMissing, "publication package disappeared before payload admission")
		}
	}
	return nil
}

func (b *backend) checkPublicationPackage(ctx context.Context, packageName string, source repositoryRecord, opts PublicationOptions) (bool, error) {
	if !opts.PlatformToken {
		// The public opt-in never relaxes an independent credential's policy.
		return b.checkPackagePrivacy(ctx, packageName, source, opts.Options, true)
	}
	record, exists, err := b.lookupPackage(ctx, packageName, source, opts.Options)
	if err != nil {
		return false, err
	}
	if !exists {
		if !isPrivateRepository(source) {
			return false, e.New(e.CodeTrustPolicyMissing, "seeding a platform-token destination requires a private/internal publishing repository")
		}
		return false, nil
	}
	if !privateVisibility(record.Visibility) && !(opts.AllowPublicPackages && record.Visibility == "public") {
		return false, e.New(e.CodeTrustPolicyMissing, "destination package %q requires private/internal visibility or publication.allowPublicPackages for public visibility", packageName)
	}
	if privateVisibility(record.Visibility) && isPrivateRepository(source) {
		if err := validatePresentPrivateLink(record.Repository); err != nil {
			return false, err
		}
		return true, nil
	}
	if !linkedPackageRepository(record, source) {
		return false, e.New(e.CodeTrustPolicyMissing, "platform-token destination package %q must be linked to the authenticated publishing repository", packageName)
	}
	return true, nil
}
