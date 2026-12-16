// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"io"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

// LocalTestInputProvider opens only captured local Runs. A successful caller
// owns the returned handle and must close it after all diagnostic work.
type LocalTestInputProvider struct{}

var _ testinput.Provider = LocalTestInputProvider{}

func (LocalTestInputProvider) Open(ctx context.Context, attemptDirectory string) (testinput.Inputs, error) {
	owner, err := CaptureLocalDiagnosticArtifacts(ctx, attemptDirectory)
	if err != nil {
		return nil, err
	}
	return localTestInputs{owner: owner}, nil
}

func (provider LocalTestInputProvider) Build(ctx context.Context, request testinput.BuildRequest, admit func(testinput.Record) error) (testinput.Inputs, error) {
	if ctx == nil || admit == nil || request.Definition == "" || request.Environment == "" || request.Attempt == "" || request.GeneratorVersion == "" {
		return nil, e.New(e.CodeUsage, "building test inputs requires context, admission, Definition, Environment, attempt and generator version")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "building test inputs canceled")
	}
	prepared, err := PrepareCapturedFiles(ctx, ".", request.Definition, request.Environment, request.GeneratorVersion, request.Attempt)
	if err != nil {
		return nil, err
	}
	if err := prepared.AdmitLocalDiagnosticCapture(); err != nil {
		return nil, err
	}
	planned, err := prepared.TestInputs()
	if err != nil {
		return nil, err
	}
	if err := admit(planned); err != nil {
		var coded *e.Error
		if errors.As(err, &coded) {
			return nil, err
		}
		return nil, e.Wrap(e.CodeGateUnmet, err, "planned test inputs refused")
	}
	run, err := ExecuteLocal(ctx, prepared, LocalOptions{AttemptsRoot: request.AttemptsRoot, Stdout: request.Stdout, Stderr: request.Stderr})
	if err != nil {
		return nil, err
	}
	if run == nil || run.Status != RunComplete {
		return nil, e.New(e.CodeGateUnmet, "local build did not complete")
	}
	directory := LocalAttemptDirectory(request.AttemptsRoot, run.Attempt)
	inputs, err := provider.Open(ctx, directory)
	if err != nil {
		code := e.CodeVerifyFailed
		var coded *e.Error
		if errors.As(err, &coded) {
			code = coded.Code
		}
		return nil, e.Wrap(code, err, "built Run %q was kept; bind it later", directory)
	}
	record, err := inputs.Record()
	if err == nil && (record.Source.Attempt != run.Attempt || record.Source.PlanDigest != run.PlanDigest || record.Source.ContentSubject != run.ContentSubject) {
		err = e.New(e.CodeVerifyFailed, "Run at %q differs from the completed local build", directory)
	}
	if err != nil {
		return nil, errors.Join(err, inputs.Close())
	}
	return inputs, nil
}

// Do not embed the owner: its Plan and publication description are not part
// of the test input interface.
type localTestInputs struct{ owner *LocalDiagnosticArtifacts }

func (in localTestInputs) Record() (testinput.Record, error) {
	state := in.owner.state
	state.mu.RLock()
	defer state.mu.RUnlock()
	if state.closed || state.capture == nil {
		return testinput.Record{}, e.New(e.CodeGateUnmet, "local test inputs are closed")
	}
	return testinput.Decode([]byte(state.testInputs))
}

func (in localTestInputs) Hold(ctx context.Context, use func(context.Context) error) error {
	if use == nil {
		return e.New(e.CodeUsage, "test inputs require a callback")
	}
	return in.owner.WithDiagnosticOperation(ctx, func(ctx context.Context, _ LocalDiagnosticDescription) error {
		return use(ctx)
	})
}

func (in localTestInputs) WriteExecutable(ctx context.Context, output, component string, maxBytes int64, w io.Writer) (string, error) {
	if ctx == nil || w == nil || maxBytes <= 0 || output == "" || component == "" {
		return "", e.New(e.CodeUsage, "executable streaming requires context, output, component, destination and a positive byte limit")
	}
	if err := ctx.Err(); err != nil {
		return "", e.Wrap(e.CodeTimeout, err, "executable streaming canceled")
	}
	record, err := in.Record()
	if err != nil {
		return "", err
	}
	for _, out := range record.Outputs {
		if out.Name != output {
			continue
		}
		for _, producer := range out.Producers {
			if producer.Component != component || !producer.ExecutableMember {
				continue
			}
			member, err := in.owner.WriteExecutableMember(ctx, output, component, out.Platform, maxBytes, w)
			if err != nil {
				return "", err
			}
			if member.PayloadDigest != producer.SubjectDigest {
				return "", e.New(e.CodeVerifyFailed, "executable differs from its checked test input")
			}
			return member.PayloadDigest, nil
		}
	}
	return "", e.New(e.CodeEngineCapability, "test input is not a named native executable")
}

// WriteImageArchive writes the platform's native image of one OCI image output
// from held local bytes to a new archive at path, named with imageName: the
// output itself, or an image index's child for platform. The archive must hold
// the manifest the record names for it.
func (in localTestInputs) WriteImageArchive(ctx context.Context, output, platform, imageName, path string) (string, string, error) {
	if ctx == nil || output == "" || platform == "" || imageName == "" || path == "" {
		return "", "", e.New(e.CodeUsage, "image archive staging requires context, output, image name and destination")
	}
	if err := ctx.Err(); err != nil {
		return "", "", e.Wrap(e.CodeTimeout, err, "image archive staging canceled")
	}
	record, err := in.Record()
	if err != nil {
		return "", "", err
	}
	for _, out := range record.Outputs {
		if out.Name != output {
			continue
		}
		if out.Format != OutputOCI {
			break
		}
		manifest := ""
		if out.Platform == platform && !out.MultiPlatform {
			manifest = out.Digest
		}
		for _, child := range out.Children {
			if child.Platform == platform {
				manifest = child.Digest
			}
		}
		if manifest == "" {
			break
		}
		archive, err := in.owner.WriteImageArchive(ctx, output, platform, imageName, path)
		if err != nil {
			return "", "", err
		}
		if archive.ManifestDigest != manifest {
			return "", "", e.New(e.CodeVerifyFailed, "image archive differs from its checked test input")
		}
		return archive.ManifestDigest, archive.ArchiveDigest, nil
	}
	return "", "", e.New(e.CodeEngineCapability, "test input is not a named OCI image built for %s", platform)
}

func (in localTestInputs) Close() error { return in.owner.Close() }
