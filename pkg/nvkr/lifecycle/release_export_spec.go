// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"io"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/documentpath"
	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
)

type ExportPreviewOptions struct {
	SpecPath  string
	Reference string
	Policy    VerificationPolicy
	Consumer  ConsumerOptions
}

func PreviewReleaseExport(ctx context.Context, options ExportPreviewOptions) ([]byte, error) {
	return previewReleaseExportWithConsumer(ctx, options, NewConsumer)
}

func previewReleaseExportWithConsumer(ctx context.Context, options ExportPreviewOptions, newConsumer func(ConsumerOptions) (*Consumer, error)) ([]byte, error) {
	if err := options.Policy.Validate(); err != nil {
		return nil, err
	}
	if options.Policy.Lane == LaneQualified {
		return nil, e.New(e.CodeEngineCapability, "qualified Release verification requires authenticated discovery, clearance, trusted-time, status, and publication-commit adapters")
	}
	if options.Policy.Scope == ScopeRelease {
		return nil, e.New(e.CodeEngineCapability, "pipeline-attested full Release verification requires qualification and lifecycle-state adapters")
	}
	if options.Policy.Lane != LanePipeline || (options.Policy.Scope != ScopeAuthenticity && options.Policy.Scope != ScopeArtifactPublication) {
		return nil, e.New(e.CodeEngineCapability, "full payload verification requires artifact-publication scope; use Authenticate for authenticity scope")
	}
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "release export preview requires a context")
	}
	consumer, err := newConsumer(options.Consumer)
	if err != nil {
		return nil, err
	}
	verifier := consumer.verifier
	if verifier == nil {
		verifier, err = consumer.verifierFor(options.Policy)
		if err != nil {
			return nil, err
		}
	}
	admission, ok := verifier.(interface{ AdmitBoundedVerification() error })
	if !ok {
		return nil, e.New(e.CodeEngineCapability, "release export requires bounded verification")
	}
	if err := admission.AdmitBoundedVerification(); err != nil {
		return nil, err
	}
	consumer.verifier = verifier
	return previewReleaseExport(ctx, options, consumer)
}

func previewReleaseExport(ctx context.Context, options ExportPreviewOptions, consumer *Consumer) ([]byte, error) {
	timeout := options.Consumer.Timeout
	if timeout == 0 {
		timeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	spec, schema, err := previewSpec(ctx, options.SpecPath)
	if err != nil {
		return nil, err
	}
	var publication delivery.PublicationDescription
	if options.Policy.Scope == ScopeAuthenticity {
		held, err := consumer.Authenticate(ctx, options.Reference, options.Policy)
		if err != nil {
			return nil, err
		}
		defer func() { _ = held.Close() }()
		description, err := held.Description()
		if err != nil {
			return nil, err
		}
		publication.Reference = description.Subject
		for _, artifact := range description.Artifacts {
			publication.Outputs = append(publication.Outputs, delivery.PublicationOutput{Output: artifact})
		}
	} else {
		held, err := consumer.Verify(ctx, options.Reference, options.Policy)
		if err != nil {
			return nil, err
		}
		defer func() { _ = held.Close() }()
		held.mu.RLock()
		publication, err = held.publication.Description(held.release.Subject)
		held.mu.RUnlock()
		if err != nil {
			return nil, err
		}
	}
	description, err := releaseview.Describe(publication, releaseview.Options{})
	if err != nil {
		return nil, err
	}
	return fillPreview(ctx, spec, schema, description)
}

func PreviewReleaseExportOffline(ctx context.Context, specPath, descriptionPath, reference string) ([]byte, error) {
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "release export preview requires a context")
	}
	spec, schema, err := previewSpec(ctx, specPath)
	if err != nil {
		return nil, err
	}
	raw, err := readPreviewFile(ctx, descriptionPath, 16<<20)
	if err != nil {
		return nil, err
	}
	description, err := releaseexport.DecodeDescription(raw)
	if err != nil {
		return nil, err
	}
	if reference != "" && reference != description.Reference {
		return nil, e.New(e.CodeInvalidCatalog, "reference differs from release description")
	}
	return fillPreview(ctx, spec, schema, description)
}

func previewSpec(ctx context.Context, path string) (*releaseexport.Spec, *releaseexport.Schema, error) {
	raw, err := readPreviewFile(ctx, path, documentpath.MaxBytes)
	if err != nil {
		return nil, nil, err
	}
	spec, err := releaseexport.DecodeSpec(raw)
	if err != nil {
		return nil, nil, err
	}
	if spec.Schema.Pin != "" {
		return nil, nil, e.New(e.CodeEngineCapability, "pinned release export schemas are not supported for local preview")
	}
	schema, err := releaseexport.LocalSchema(ctx, path, spec)
	return spec, schema, err
}

func readPreviewFile(ctx context.Context, path string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "reading release export input")
	}
	f, _, err := securepath.OpenRegular(path)
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "reading release export input")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "reading release export input")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "reading release export input")
	}
	if int64(len(raw)) > limit {
		return nil, e.New(e.CodeInvalidCatalog, "release export input exceeds size limit")
	}
	return raw, nil
}

func fillPreview(ctx context.Context, spec *releaseexport.Spec, schema *releaseexport.Schema, description releaseview.Description) ([]byte, error) {
	facts, err := releaseexport.FactsFromDescription(description)
	if err != nil {
		return nil, err
	}
	raw, err := releaseexport.Fill(spec, facts, schema)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "release export preview canceled")
	}
	return raw, nil
}
