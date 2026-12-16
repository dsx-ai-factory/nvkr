// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

const testInputsFile = "test-inputs.json"

// TestInputs returns a detached description of the planned producers, with
// the attempt name but no observed digests or content subject.
func (prepared *PreparedRun) TestInputs() (testinput.Record, error) {
	if prepared == nil || prepared.run == nil || prepared.plan == nil {
		return testinput.Record{}, e.New(e.CodeUsage, "test inputs require a prepared Run")
	}
	return plannedTestInputs(prepared.plan, prepared.run)
}

func plannedTestInputs(plan *factory.Plan, run *Run) (testinput.Record, error) {
	record, err := factory.TestInputs(plan)
	if err != nil {
		return testinput.Record{}, err
	}
	if record.Source.PlanDigest != run.PlanDigest {
		return testinput.Record{}, e.New(e.CodePipelineDrift, "test inputs differ from the prepared Plan")
	}
	record.Source.Attempt = run.Attempt
	return record, nil
}

// Both completion and replay have already checked the exact output set. Join
// only those observations, in frozen slot order, never siblings by Build Digest.
func completeTestInputs(plan *factory.Plan, run *Run, subjects map[string][]delivery.BuildSubject) ([]byte, error) {
	if run.Status != RunComplete || run.ContentSubject == "" {
		return nil, e.New(e.CodeGateUnmet, "test inputs require a complete Run")
	}
	record, err := plannedTestInputs(plan, run)
	if err != nil {
		return nil, err
	}
	record.Source.ContentSubject = run.ContentSubject
	if len(record.Outputs) != len(run.Observed) {
		return nil, e.New(e.CodeReleaseIncomplete, "test input output count differs from the Run")
	}
	for i := range record.Outputs {
		out, observed := &record.Outputs[i], run.Observed[i]
		if out.Name != observed.Name || out.Format != observed.Kind || out.BuildDigest != observed.BuildDigest ||
			out.MultiPlatform != (observed.ImageIndex != nil || observed.ExecutableIndex != nil) ||
			(observed.OS != "" && out.Platform != observed.OS+"/"+observed.Arch) || len(out.Producers) != len(observed.Components) {
			return nil, e.New(e.CodeVerifyFailed, "test input %q differs from its checked output", out.Name)
		}
		out.Digest = observed.Digest
		if len(out.Children) > 0 {
			if observed.ImageIndex == nil || len(observed.ImageIndex.Children) != len(out.Children) {
				return nil, e.New(e.CodeVerifyFailed, "test input %q differs from its checked image index", out.Name)
			}
			for j := range out.Children {
				child := &out.Children[j]
				matches := 0
				for _, held := range observed.ImageIndex.Children {
					if held.Platform == child.Platform {
						matches++
						if held.BuildDigest != child.BuildDigest || !canonical.IsDigest(held.ManifestDigest) {
							return nil, e.New(e.CodeVerifyFailed, "test input %q differs from its checked %s child", out.Name, child.Platform)
						}
						child.Digest = held.ManifestDigest
					}
				}
				if matches != 1 {
					return nil, e.New(e.CodeVerifyFailed, "test input %q must have exactly one checked %s child", out.Name, child.Platform)
				}
			}
		}
		for j := range out.Producers {
			producer := &out.Producers[j]
			if producer.Component != observed.Components[j] {
				return nil, e.New(e.CodeVerifyFailed, "test input %q differs from its checked components", out.Name)
			}
			if !producer.ExecutableMember {
				continue
			}
			for _, subject := range subjects[out.Name] {
				if subject.Component != producer.Component {
					continue
				}
				if producer.SubjectDigest != "" || !canonical.IsDigest(subject.Digest) {
					return nil, e.New(e.CodeVerifyFailed, "ambiguous or invalid subject for %q in %q", producer.Component, out.Name)
				}
				producer.SubjectDigest = subject.Digest
			}
		}
	}
	if err := record.Validate(); err != nil {
		return nil, err
	}
	return canonical.Marshal(record)
}

// Publish the descriptive sibling first. Only lifecycle.json commits a Run;
// an interrupted write cannot turn a test record into a completed attempt.
// Without a transaction the bool reports that no failed record may follow: the Run
// record linked, or the written test-inputs.json could not be removed. With a
// transaction it reports only whether the Run record linked.
func (deps localExecutionDependencies) writeLocalRecords(ctx context.Context, path string, plan *factory.Plan, run *Run,
	subjects map[string][]delivery.BuildSubject, transaction *diskAttemptTransaction,
) (bool, error) {
	if run.Status != RunComplete {
		return deps.writeRecordState(ctx, path, run)
	}
	raw, err := completeTestInputs(plan, run, subjects)
	if err != nil {
		return false, err
	}
	sibling := filepath.Join(filepath.Dir(path), testInputsFile)
	inputsLinked, err := writeLifecycleRecordState(ctx, sibling, raw, (*os.File).Sync)
	if transaction != nil {
		transaction.inputsLinked = inputsLinked
	}
	var linked bool
	if err == nil {
		linked, err = deps.writeRecordState(ctx, path, run)
	}
	if err != nil && inputsLinked && !linked && transaction == nil {
		if cleanup := os.Remove(sibling); cleanup != nil {
			return true, e.Wrap(e.CodeImmutableViolation, errors.Join(err, cleanup), "rolling back local test inputs")
		}
	}
	return linked, err
}

func readStoredTestInputs(ctx context.Context, root *os.File) ([]byte, error) {
	source, info, err := securepath.OpenChild(root, testInputsFile, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil // Older attempts have no sibling. Never backfill them.
	}
	if err != nil {
		return nil, e.Wrap(e.CodePipelineDrift, err, "opening local test inputs")
	}
	defer source.Close()
	raw, err := readLocalMetadataFile(ctx, source, info, factory.MaxPlanBytes+MaxRunRecordBytes)
	if ctx.Err() != nil {
		return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "reading local test inputs")
	}
	if err != nil {
		return nil, e.Wrap(e.CodePipelineDrift, err, "reading local test inputs")
	}
	return raw, nil
}

func replayTestInputs(inputs *localQualificationInputs, held []delivery.PublicationOutput, stored []byte) ([]byte, error) {
	// The original Run omits ordinary platforms and build subjects. Rejoin
	// them from the checked publication; disks were checked separately.
	run := inputs.run
	run.Observed = slices.Clone(run.Observed)
	subjects := make(map[string][]delivery.BuildSubject)
	for i, observed := range run.Observed {
		if observed.Kind == OutputDiskImage {
			continue
		}
		if len(held) == 0 || held[0].Name != observed.Name || held[0].Digest != observed.Digest {
			return nil, e.New(e.CodeVerifyFailed, "held test input differs from output %q", observed.Name)
		}
		out := held[0]
		held = held[1:]
		if (out.Kind == OutputExecutable || out.Kind == OutputOCI) && out.ExecutableIndex == nil && out.ImageIndex == nil && out.OS == "" {
			return nil, e.New(e.CodeVerifyFailed, "held test input %q lacks its platform", observed.Name)
		}
		run.Observed[i] = out.Output
		subjects[out.Name] = out.BuildSubjects
	}
	if len(held) != 0 {
		return nil, e.New(e.CodeVerifyFailed, "unexpected held test inputs")
	}
	raw, err := completeTestInputs(inputs.plan, &run, subjects)
	if err != nil {
		return nil, err
	}
	if stored != nil && !bytes.Equal(stored, raw) {
		return nil, e.New(e.CodePipelineDrift, "stored test inputs differ from the replayed local Run")
	}
	return raw, nil
}
