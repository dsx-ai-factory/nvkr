// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/observation"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"github.com/urfave/cli/v2"
)

type observeAuthenticate func(context.Context, string, lifecycle.VerificationPolicy, lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error)

type observeOperations struct {
	authenticate observeAuthenticate
	preflight    func(context.Context, lifecycle.ConsumerOptions) error
}

func authenticateObservationRelease(ctx context.Context, reference string, policy lifecycle.VerificationPolicy, options lifecycle.ConsumerOptions) (*lifecycle.AuthenticatedRelease, error) {
	consumer, err := lifecycle.NewConsumer(options)
	if err != nil {
		return nil, err
	}
	return consumer.Authenticate(ctx, reference, policy)
}

func cmdObserve() *cli.Command {
	return cmdObserveWithOperations(observeOperations{authenticate: authenticateObservationRelease, preflight: func(ctx context.Context, options lifecycle.ConsumerOptions) error {
		signer, err := sign.NewPinnedCosignSigner(options.CosignBinary, options.CosignDigest)
		if err != nil {
			return err
		}
		return signer.Preflight(ctx)
	}})
}

func cmdObserveWithOperations(operations observeOperations) *cli.Command {
	return &cli.Command{
		Name: "observe", Usage: "read scoped cluster facts and optionally compare with an authenticated Release",
		Description: "Unsigned private diagnostics only, with no qualification or release-gate authority. Use a local --snapshot, or an explicit pinned static --kubeconfig with --context and --namespace. --release and --profile require each other. Completed comparisons exit zero even when mismatched or unverified; collection failures retain partial facts and their coded status. No real-cluster acceptance is recorded.",
		Flags: append([]cli.Flag{
			&cli.StringFlag{Name: "snapshot", Usage: "bounded local AICR snapshot file (reporter-asserted)"},
			&cli.StringFlag{Name: "kubeconfig", Usage: "owner-only static kubeconfig with embedded CA and token or certificate"},
			&cli.StringFlag{Name: "kubeconfig-digest", Usage: "exact SHA-256 pin of the kubeconfig bytes"},
			&cli.StringFlag{Name: "context", Usage: "exact context from the single-context kubeconfig"},
			&cli.StringSliceFlag{Name: "namespace", Usage: "namespace to list Pods in (repeatable)"},
			&cli.StringFlag{Name: "selector", Usage: "Pod label selector; omitted selects all Pods in the named namespaces"},
			&cli.StringFlag{Name: "expected-cluster-uid", Usage: "restrict live reads to this kube-system namespace UID"},
			&cli.DurationFlag{Name: "collection-timeout", Value: 30 * time.Second, Usage: "bound live collection (at most 2m)"},
			&cli.IntFlag{Name: "max-requests", Usage: "live request budget (0 selects library default)"},
			&cli.Int64Flag{Name: "max-bytes", Usage: "live response body byte budget (0 selects library default)"},
			&cli.Int64Flag{Name: "page-size", Usage: "live list page size (0 selects library default)"},
			&cli.IntFlag{Name: "max-pages", Usage: "live pages per list (0 selects library default)"},
			&cli.StringFlag{Name: "release", Usage: "publication root repository@sha256:digest; requires --profile and signer policy"},
			&cli.StringFlag{Name: "profile", Usage: "bounded JSON ComparisonProfile invocation settings; requires --release"},
			&cli.StringFlag{Name: "identity-regexp", Usage: "regular expression matching the accepted signing identity"},
			&cli.StringFlag{Name: "issuer", Usage: "accepted signing certificate OIDC issuer"},
			&cli.StringFlag{Name: "cosign", Usage: "cosign executable used for Release authentication"},
			&cli.StringFlag{Name: "cosign-digest", Usage: "expected SHA-256 digest of the cosign executable"},
			&cli.StringFlag{Name: "workspace", Usage: "temporary Release verification storage parent"},
			&cli.BoolFlag{Name: "anonymous", Usage: "disable ambient registry credentials"},
			&cli.BoolFlag{Name: "plain-http", Usage: "use HTTP for a local Release registry"},
			&cli.BoolFlag{Name: "no-cache", Usage: "disable Release authenticity metadata cache"},
			&cli.StringFlag{Name: "format", Value: "text", Usage: "text or json diagnostic encoding"},
			&cli.StringFlag{Name: "out-dir", Usage: "new canonical absolute private directory instead of stdout (0700; files 0600)"},
			&cli.DurationFlag{Name: "timeout", Value: 2 * time.Minute, Usage: "bound the invocation; failed collection gets a separate 5s diagnostic output budget"},
		}, commandPresentationFlags()...),
		Action: func(c *cli.Context) error { return runObserve(c, operations) },
	}
}

func runObserve(c *cli.Context, operations observeOperations) error {
	if c.NArg() != 0 || c.Duration("timeout") <= 0 || (c.String("format") != "text" && c.String("format") != "json") {
		return e.New(e.CodeUsage, "observe takes flags only, text or json format, and a positive timeout")
	}
	if c.String("ui") != "plain" && c.String("ui") != "auto" {
		return e.New(e.CodeUsage, "observe supports --ui=plain or auto")
	}
	// Pair presence as well as values: explicitly empty inputs never enable an
	// ambient fallback or silently disable a requested comparison/destination.
	for _, name := range []string{"snapshot", "kubeconfig", "kubeconfig-digest", "context", "release", "profile", "out-dir", "expected-cluster-uid", "cosign", "cosign-digest", "workspace", "identity-regexp", "issuer"} {
		if c.IsSet(name) && c.String(name) == "" {
			return e.New(e.CodeUsage, "observe --%s requires a non-empty value", name)
		}
	}
	comparison := c.IsSet("release")
	if comparison != c.IsSet("profile") {
		return e.New(e.CodeUsage, "observe requires --release and --profile together")
	}
	imported := c.IsSet("snapshot")
	liveFlags := []string{"kubeconfig", "kubeconfig-digest", "context", "namespace", "selector", "expected-cluster-uid", "collection-timeout", "max-requests", "max-bytes", "page-size", "max-pages"}
	if imported {
		for _, name := range liveFlags {
			if c.IsSet(name) {
				return e.New(e.CodeUsage, "observe --snapshot cannot be combined with live flags")
			}
		}
	} else if c.String("kubeconfig") == "" || c.String("kubeconfig-digest") == "" || c.String("context") == "" || len(c.StringSlice("namespace")) == 0 {
		return e.New(e.CodeUsage, "observe requires --snapshot or --kubeconfig, --kubeconfig-digest, --context and --namespace")
	}
	if !comparison {
		for _, name := range []string{"identity-regexp", "issuer", "cosign", "cosign-digest", "workspace", "anonymous", "plain-http", "no-cache"} {
			if c.IsSet(name) {
				return e.New(e.CodeUsage, "observe Release verification flags require --release and --profile")
			}
		}
	}
	ctx, cancel := context.WithTimeout(c.Context, c.Duration("timeout"))
	defer cancel()
	opts := observation.LiveOptions{KubeconfigPath: c.String("kubeconfig"), KubeconfigDigest: c.String("kubeconfig-digest"), Context: c.String("context"), ExpectedClusterUID: c.String("expected-cluster-uid"),
		Scope:   observation.LiveScope{Namespaces: c.StringSlice("namespace"), PodLabelSelector: c.String("selector")},
		Budgets: observation.LiveBudgets{Timeout: c.Duration("collection-timeout"), MaxRequests: c.Int("max-requests"), MaxBytes: c.Int64("max-bytes"), PageSize: c.Int64("page-size"), MaxPages: c.Int("max-pages")}}
	if !imported {
		if c.Duration("collection-timeout") <= 0 {
			return e.New(e.CodeUsage, "observe requires a positive collection timeout")
		}
		if err := observation.CheckLiveCapability(ctx, opts); err != nil {
			return err
		}
	}
	if c.IsSet("out-dir") {
		if err := observation.CheckPrivateOutputDir(ctx, c.String("out-dir")); err != nil {
			return err
		}
	}
	var prepared *observation.PreparedLive
	if !imported {
		var err error
		prepared, err = observation.PrepareLive(ctx, opts)
		if err != nil {
			return err
		}
		defer func() { _ = prepared.Close() }()
	}
	var snap *observation.Snapshot
	if imported {
		var err error
		snap, err = observation.LoadSnapshotFile(ctx, c.String("snapshot"))
		if err != nil {
			return err
		}
	}
	var plan *observation.FrozenComparisonPlan
	if comparison {
		policy := lifecycle.VerificationPolicy{Lane: lifecycle.LanePipeline, Scope: lifecycle.ScopeAuthenticity, IdentityRegexp: c.String("identity-regexp"), Issuer: c.String("issuer")}
		if err := policy.Validate(); err != nil {
			return err
		}
		if err := delivery.ValidatePublicationReference(c.String("release")); err != nil {
			return err
		}
		options := lifecycle.ConsumerOptions{Timeout: c.Duration("timeout"), CosignBinary: c.String("cosign"), CosignDigest: c.String("cosign-digest"), WorkspaceRoot: c.String("workspace"), DisableMetadataCache: c.Bool("no-cache"), Registry: delivery.RegistryOptions{Anonymous: c.Bool("anonymous"), PlainHTTP: c.Bool("plain-http")}}
		profile, err := loadObserveProfile(ctx, c.String("profile"))
		if err != nil {
			return err
		}
		if operations.preflight != nil {
			if err := operations.preflight(ctx, options); err != nil {
				return err
			}
		}
		authenticated, err := operations.authenticate(ctx, c.String("release"), policy, options)
		if err != nil {
			return err
		}
		// An independent immutable baseline survives closing the source receipt.
		baseline, err := observation.NewBaselineFromLifecycle(authenticated)
		closeErr := authenticated.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		plan, err = observation.AdmitComparisonPlan(baseline, profile)
		if err != nil {
			return err
		}
	}
	var report *observation.ComparisonReport
	var collectionErr error
	if imported {
		if plan != nil {
			report, collectionErr = observation.CompareSnapshot(ctx, snap, plan)
		}
	} else {
		snap, report, collectionErr = prepared.Collect(ctx, plan)
	}
	if snap == nil {
		return collectionErr
	}
	outputCtx := ctx
	if collectionErr != nil {
		// Permit bounded partial diagnostics after the collection deadline or
		// cancellation. Never retry collection or replace its owning error.
		var stop context.CancelFunc
		outputCtx, stop = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
	}
	var outputErr error
	if c.IsSet("out-dir") {
		_, outputErr = observation.WritePrivateOutputDirFormat(outputCtx, c.String("out-dir"), snap, report, c.String("format"))
	} else {
		var raw bytes.Buffer
		outputErr = observation.FormatDiagnosticContext(outputCtx, &raw, snap, report, c.String("format"))
		if outputErr == nil {
			outputErr = writeObserveOutput(outputCtx, c.App.Writer, raw.Bytes())
		}
	}
	if collectionErr != nil {
		return errors.Join(collectionErr, outputErr)
	}
	return outputErr
}

// This is an invocation-settings decoder, not a new protocol or validator.
// Standard JSON decoding and the existing canonical document checker reject
// unknown fields, duplicate keys and trailing documents; observation owns all
// semantic admission after lifecycle authenticates the baseline.
func loadObserveProfile(ctx context.Context, path string) (observation.ComparisonProfile, error) {
	var profile observation.ComparisonProfile
	raw, err := readBoundedRegularInput(ctx, path, 1<<20)
	if err != nil {
		if ctx.Err() != nil {
			return profile, e.New(e.CodeTimeout, "observe: profile read interrupted")
		}
		return profile, e.New(e.CodeUsage, "observe: profile must be a bounded local regular file")
	}
	if err := canonical.ValidateFoldedJSONDocument(raw); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return profile, e.New(e.CodeUsage, "observe: profile must contain one JSON object with unique keys")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&profile); err != nil {
		return profile, e.New(e.CodeUsage, "observe: invalid JSON ComparisonProfile")
	}
	return profile, nil
}
