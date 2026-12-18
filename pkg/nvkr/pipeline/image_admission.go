// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/containerruntime"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
)

// ImageAccess describes materialization permission, not proof of image bytes.
// This owner never accepts credentials as input; a pull runs the runtime with
// the caller's own configuration, and private credentials belong to a separate
// preparation phase. Empty and unknown routes fail admission.
type ImageAccess string

const (
	ImagePreparedOnly  ImageAccess = "prepared-only"
	ImageAnonymous     ImageAccess = "anonymous"
	ImageScopedReader  ImageAccess = "scoped-reader"
	ImageMeasuredLocal ImageAccess = "measured-local-image"
)

// PreparedImage is a process-local, point-in-time admission receipt. Its private
// fields bind the exact subject, platform, local image ID and runtime identity.
// A Docker containerd ID is a manifest digest; a classic ID is a config digest.
// It is not qualification evidence or a continuing grant to a daemon's store.
type PreparedImage struct {
	subject, platform, runtimeIdentity, digest, configID string
}

type imageOutput func(context.Context, ...string) ([]byte, error)

var errPreparedImageUnavailable = errors.New("prepared image is unavailable")

// PrepareContainerImage authenticates local bytes first. Only the anonymous
// route, meaning one that needs no credentials NVKR supplies, can materialize a
// missing image, with the runtime's own configuration. A present invalid image never
// triggers a pull, and private misses require a new scoped preparation phase.
func PrepareContainerImage(ctx context.Context, runtimeBinary, image, platform string, access ImageAccess) (*PreparedImage, error) {
	return prepareContainerImage(ctx, runtimeBinary, image, platform, access, false)
}

// PrepareEmulatedContainerImage admits an image for a diagnostic Docker
// container that may run under emulation. Unlike PrepareContainerImage it does
// not require the daemon's native platform, and it inspects the requested
// platform of a multi-platform image: a variant present only for another
// platform is a miss, which the anonymous route pulls and every other route
// refuses. The pull uses the caller's Docker configuration.
func PrepareEmulatedContainerImage(ctx context.Context, image, platform string, access ImageAccess) (*PreparedImage, error) {
	return prepareContainerImage(ctx, "docker", image, platform, access, true)
}

func prepareContainerImage(ctx context.Context, runtimeBinary, image, platform string, access ImageAccess, emulated bool) (receipt *PreparedImage, returnErr error) {
	if err := requireRunContext(ctx, "image admission"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	defer func() {
		returnErr = mapCancellation(ctx, returnErr, "image admission")
		if returnErr != nil {
			receipt = nil
		}
	}()
	if err := validateImageAccess(image, platform, access); err != nil {
		return nil, err
	}
	if err := containerruntime.Validate(runtimeBinary); err != nil {
		return nil, e.New(e.CodeEngineCapability, "image admission requires Docker or Podman")
	}
	output := func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] != "pull" {
			return containerPlatformOutput(ctx, runtimeBinary, args...)
		}
		cmd := execCmd(RunOptions{Ctx: ctx}, runtimeBinary, args...)
		var diagnostic containerPlatformBuffer
		cmd.Stdout, cmd.Stderr = io.Discard, &diagnostic
		if err := runOwnedCommand(ctx, cmd); err != nil {
			return nil, containerPullFailure(ctx, platform, err, &diagnostic)
		}
		return nil, nil
	}
	identity, err := runtimeIdentity(ctx, runtimeBinary, platform, !emulated, output)
	if err != nil {
		return nil, err
	}
	return admitImage(ctx, image, platform, access, identity, output, emulated)
}

// RequireFor reauthenticates without network access. Callers must additionally
// launch with --pull=never so eviction cannot become implicit materialization.
func (image *PreparedImage) RequireFor(ctx context.Context, runtimeBinary, subject, platform string) error {
	if image == nil || image.runtimeIdentity == "" || image.subject != subject || image.platform != platform {
		return e.New(e.CodePreflightFailed, "prepared image receipt does not bind this subject and platform")
	}
	observed, err := PrepareContainerImage(ctx, runtimeBinary, subject, platform, ImagePreparedOnly)
	if err != nil {
		return err
	}
	return image.requireObserved(observed)
}

func (image *PreparedImage) requireObserved(observed *PreparedImage) error {
	if image == nil || observed == nil || image.runtimeIdentity == "" || *image != *observed {
		return e.New(e.CodePreflightFailed, "prepared image or runtime changed after admission")
	}
	return nil
}

func validateImageAccess(image, platform string, access ImageAccess) error {
	if platform != "linux/amd64" && platform != "linux/arm64" {
		return e.New(e.CodeEngineCapability, "container execution platform %q is unsupported", platform)
	}
	switch access {
	case ImagePreparedOnly, ImageAnonymous, ImageScopedReader, ImageMeasuredLocal:
	default:
		return e.New(e.CodeEngineCapability, "unsupported image access route %q", access)
	}
	local := canonical.IsDigest(image)
	if access == ImageMeasuredLocal && !local || local && (access == ImageAnonymous || access == ImageScopedReader) {
		return e.New(e.CodeEngineCapability, "image source differs from admitted access route")
	}
	if !local {
		if _, err := name.NewDigest(image); err != nil {
			return e.Wrap(e.CodeUnpinnedSource, err, "image admission requires a registry subject")
		}
		if _, err := imageManifestDigest(image); err != nil {
			return e.Wrap(e.CodeUnpinnedSource, err, "image admission requires an immutable subject")
		}
	}
	return nil
}

func admitContainerImage(ctx context.Context, image, platform string, access ImageAccess, identity string, output imageOutput) (*PreparedImage, error) {
	return admitImage(ctx, image, platform, access, identity, output, false)
}

// admitImage inspects image, or with inspectPlatform only its variant for
// platform, and pulls a miss only on the anonymous route.
func admitImage(ctx context.Context, image, platform string, access ImageAccess, identity string, output imageOutput, inspectPlatform bool) (receipt *PreparedImage, returnErr error) {
	if err := requireRunContext(ctx, "image admission"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	defer func() {
		returnErr = mapCancellation(ctx, returnErr, "image admission")
		if returnErr != nil {
			receipt = nil
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "image admission canceled")
	}
	if err := validateImageAccess(image, platform, access); err != nil {
		return nil, err
	}
	if identity == "" {
		return nil, e.New(e.CodeEngineCapability, "image admission requires an observed runtime identity")
	}
	inspect := func() ([]byte, error) { return output(ctx, "image", "inspect", "--format", "{{json .}}", image) }
	if inspectPlatform {
		inspect = func() ([]byte, error) { return inspectVariant(ctx, output, image, platform) }
	}
	raw, err := inspect()
	if err != nil {
		if access != ImageAnonymous {
			// Repeating preparation cannot help an API too old to name the
			// platform, so say so; otherwise the image is simply missing.
			if errors.Is(err, errVariantInspection) {
				if api, below := apiBelow(ctx, output, inspectPlatformAPI); below {
					return nil, olderAPI(err, platform, api)
				}
			}
			return nil, e.Wrap(e.CodeEngineCapability, errPreparedImageUnavailable, "repeat admitted preparation")
		}
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "image admission canceled")
		}
		if _, err := output(ctx, "pull", "--platform", platform, image); err != nil {
			return nil, e.Wrap(e.CodeEngineCapability, err, "materializing anonymous image")
		}
		raw, err = inspect()
		if errors.Is(err, errVariantInspection) {
			// The pull succeeded, yet Docker still reports another platform: its
			// store keeps several, and naming one needs image inspect --platform.
			// Blame the API only when the effective version is below it.
			if api, below := apiBelow(ctx, output, inspectPlatformAPI); below {
				return nil, olderAPI(err, platform, api)
			}
			return nil, e.Wrap(e.CodeEngineCapability, err, "inspecting the %s variant of the pulled image", platform)
		}
		if err != nil {
			return nil, e.Wrap(e.CodeEngineCapability, err, "materialized image is unavailable for %s", platform)
		}
	}
	return inspectAdmittedImage(image, platform, identity, raw)
}

// errVariantInspection marks a failed inspect of the image for the requested
// platform. It wraps the runtime's own error, which says why: a missing
// variant, an older API, a timeout or a lost daemon connection.
var errVariantInspection = errors.New("inspecting the image for the requested platform failed")

// olderAPI refuses a platform that Docker's effective API version, api, is too
// old to name.
func olderAPI(err error, platform, api string) error {
	return e.Wrap(e.CodeEngineCapability, err,
		"Docker keeps several platforms of the image; admitting %s needs Docker API %s (Docker 28.1) or later, and the effective API version is %s",
		platform, inspectPlatformAPI, api)
}

// inspectPlatformAPI is the Docker API version that adds image inspect --platform.
const inspectPlatformAPI = "1.49"

// apiBelow reports the runtime's effective API version, after negotiation and
// any DOCKER_API_VERSION override, and whether it is below want. A version it
// cannot read is not reported as below.
func apiBelow(ctx context.Context, output imageOutput, want string) (string, bool) {
	raw, err := output(ctx, "version", "--format", "{{.Client.APIVersion}}")
	if err != nil {
		return "", false
	}
	api := strings.TrimSpace(string(raw))
	have, ok := apiVersion(api)
	needed, _ := apiVersion(want)
	return api, ok && (have[0] < needed[0] || have[0] == needed[0] && have[1] < needed[1])
}

// apiVersion parses a major.minor API version.
func apiVersion(version string) ([2]int, bool) {
	major, minor, ok := strings.Cut(version, ".")
	a, errA := strconv.Atoi(major)
	b, errB := strconv.Atoi(minor)
	return [2]int{a, b}, ok && errA == nil && errB == nil && a >= 0 && b >= 0
}

// inspectVariant inspects image for platform. A plain inspect works with every
// Docker; only when it reports another platform is the variant requested with
// --platform, which needs Docker API 1.49. If that fails, whatever the cause,
// the error wraps errVariantInspection and keeps the cause; admission then
// pulls the platform, which replaces what a plain inspect reports on an older
// Docker.
func inspectVariant(ctx context.Context, output imageOutput, image, platform string) ([]byte, error) {
	raw, err := output(ctx, "image", "inspect", "--format", "{{json .}}", image)
	if err != nil {
		return nil, err
	}
	var inspection packerImageInspection
	if json.Unmarshal(raw, &inspection) == nil && inspection.OS+"/"+inspection.Architecture == platform {
		return raw, nil
	}
	variant, err := output(ctx, "image", "inspect", "--platform", platform, "--format", "{{json .}}", image)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errVariantInspection, err)
	}
	return variant, nil
}

func inspectAdmittedImage(image, platform, identity string, raw []byte) (*PreparedImage, error) {
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "decoding prepared image")
	}
	var inspection packerImageInspection
	if err := json.Unmarshal(raw, &inspection); err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "decoding prepared image")
	}
	if inspection.OS+"/"+inspection.Architecture != platform {
		return nil, e.New(e.CodePreflightFailed, "prepared image platform differs from %s", platform)
	}
	id := normalizeLocalImageID(inspection.ID)
	if validateSHA256(id) != nil {
		return nil, e.New(e.CodePreflightFailed, "prepared image has no canonical local config identity")
	}
	digest := image
	if canonical.IsDigest(image) {
		if id != image {
			return nil, e.New(e.CodePreflightFailed, "prepared local image ID differs from selected ID")
		}
	} else {
		found := false
		for _, ref := range inspection.RepoDigests {
			if sameImageSubject(ref, image) {
				found = true
			}
		}
		if !found {
			return nil, e.New(e.CodePreflightFailed, "runtime did not report exact prepared repository subject")
		}
		var err error
		digest, err = imageManifestDigest(image)
		if err != nil {
			return nil, e.Wrap(e.CodeUnpinnedSource, err, "prepared image subject")
		}
	}
	return &PreparedImage{subject: image, platform: platform, runtimeIdentity: identity, digest: digest, configID: id}, nil
}

// This unqualified adapter binds the measured executable and observed daemon.
// Qualified/held consumers supply their existing held runtime identity instead.
func containerImageRuntimeIdentity(ctx context.Context, runtimeBinary, platform string, output imageOutput) (string, error) {
	return runtimeIdentity(ctx, runtimeBinary, platform, true, output)
}

// runtimeIdentity measures the runtime and observes its daemon; with native it
// also requires the daemon's own platform to be platform.
func runtimeIdentity(ctx context.Context, runtimeBinary, platform string, native bool, output imageOutput) (string, error) {
	path, err := resolveExecutionRuntime(runtimeBinary)
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", e.Wrap(e.CodeEngineCapability, err, "resolving image runtime")
	}
	digest, _, _, err := hashRegularBeneathContext(ctx, filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return "", e.Wrap(e.CodeEngineCapability, err, "measuring image runtime")
	}
	raw, err := output(ctx, "info", "--format", "{{json .}}")
	if err != nil {
		return "", e.Wrap(e.CodeEngineCapability, err, "observing image runtime")
	}
	if native {
		if err := checkContainerDaemonPlatform(raw, platform); err != nil {
			return "", err
		}
	}
	var serverID string
	if filepath.Base(runtimeBinary) == "podman" {
		serverID, err = podmanServerIdentity(raw)
	} else {
		var info struct {
			ID string `json:"ID"`
		}
		err = json.Unmarshal(raw, &info)
		serverID = info.ID
	}
	if err != nil || strings.TrimSpace(serverID) == "" {
		return "", e.New(e.CodeEngineCapability, "image runtime has no stable server identity")
	}
	version, err := output(ctx, "version", "--format", "{{json .}}")
	if err != nil {
		return "", e.Wrap(e.CodeEngineCapability, err, "observing image runtime version")
	}
	return runtimeIdentityFromOutput(digest, "", serverID, version)
}

// Runtime displays may elide Docker Hub's default registry/library prefix. These
// spellings name one repository subject; equal digests in other repositories do not.
func sameImageSubject(a, b string) bool {
	left, err := name.NewDigest(a)
	if err != nil {
		return false
	}
	right, err := name.NewDigest(b)
	return err == nil && left.Name() == right.Name()
}

// Held image and runtime-identity queries retain the sealed executable and its
// scrubbed environment, with bounded output and no raw child diagnostics.
func heldImageOutput(ctx context.Context, runtime *heldRuntimeExecutable, platform string, args ...string) ([]byte, error) {
	duration := 30 * time.Second
	if args[0] == "pull" {
		duration = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	var output, diagnostic containerPlatformBuffer
	if err := runtime.run(ctx, &output, &diagnostic, args...); err != nil {
		if args[0] == "pull" {
			return nil, containerPullFailure(ctx, platform, err, &diagnostic)
		}
		return nil, mapCancellation(ctx, e.Wrap(e.CodeEngineCapability, err, "observing held image runtime"), "observing held image runtime")
	}
	if output.overflow {
		return nil, e.New(e.CodeEngineCapability, "image runtime observation exceeds 1 MiB")
	}
	return output.buffer.Bytes(), nil
}
