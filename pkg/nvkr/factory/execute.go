// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/releaseasset"
	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/ociclosure"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

const (
	maxFactoryToolBytes         int64 = 512 << 20
	maxFactoryToolExpandedBytes int64 = 1 << 30
	maxFactoryToolEntries             = 4096
)

// LoadPlanContext admits the exact generated execution plan. The plan is not an
// authority receipt, but node execution must still reject a changed or unsafe file.
func LoadPlanContext(ctx context.Context, path string) (*Plan, error) {
	plan, _, err := loadPlanDocument(ctx, path)
	return plan, err
}

// loadPlanDocument retains the admitted packed Plan's blob integrity separately
// from producer Build identity, reconstructing tree storage before hashing.
func loadPlanDocument(ctx context.Context, path string) (*Plan, string, error) {
	plan, blob, _, err := loadPlanDocumentIdentity(ctx, path, false)
	return plan, blob, err
}

func loadPlanDocumentIdentity(ctx context.Context, path string, typed bool) (*Plan, string, string, error) {
	if ctx == nil {
		return nil, "", "", e.New(e.CodeUsage, "factory plan load requires a context")
	}
	held, err := heldfile.OpenContext(ctx, path, heldfile.Options{Label: "run-plan", MaxBytes: maxGeneratedFileBytes})
	if err != nil {
		return nil, "", "", classifyContext(ctx, e.Wrap(e.CodePipelineDrift, err, "opening factory plan"))
	}
	defer func() { _ = held.Close() }()
	raw, err := held.ReadAllContext(ctx, maxGeneratedFileBytes)
	if err != nil {
		return nil, "", "", classifyContext(ctx, e.Wrap(e.CodePipelineDrift, err, "reading factory plan"))
	}
	var fields planFields
	if err := json.Unmarshal(raw, &fields); err == nil && fields["storage"] != nil &&
		string(fields["storage"]) != `"`+packedPlanStorage+`"` {
		return loadPlanTreeIdentity(ctx, path, raw)
	}
	plan, packed, err := decodePackedPlan(ctx, raw)
	if err != nil {
		return nil, "", "", err
	}
	var digest string
	if typed {
		digest, err = plan.admittedDigest()
		if err != nil {
			return nil, "", "", err
		}
	}
	return plan, pipeline.FileDigest(packed), digest, nil
}

// ExecuteNode validates and executes one operation from the complete Plan in
// this process. It is the execute-node helper's projection of the shared
// operation session that local and hosted execution also use.
func ExecuteNode(ctx context.Context, plan *Plan, nodeID string, stdout, stderr io.Writer) error {
	return executeNode(ctx, plan, nodeID, false, stdout, stderr)
}

// ExecuteLocalNode is ExecuteNode for a contained operation its local Run
// launched. It admits in-Run tools with the local Run's rules.
func ExecuteLocalNode(ctx context.Context, plan *Plan, nodeID string, stdout, stderr io.Writer) error {
	return executeNode(ctx, plan, nodeID, true, stdout, stderr)
}

func executeNode(ctx context.Context, plan *Plan, nodeID string, local bool, stdout, stderr io.Writer) error {
	node, err := admitOperation(ctx, plan, nodeID, local)
	if err != nil {
		return err
	}
	plan, err = localRunFromEnvironment(plan, os.Getenv)
	if err != nil {
		return err
	}
	return newOperationSession(plan, compiledPlacement(plan), stdout, stderr).dispatch(ctx, plan, node)
}

// localRunFromEnvironment propagates the Run-wide start its launcher names, so
// a contained operation binds the same invocation. The value is descriptive and
// caller-supplied, not proof that RunLocal launched the operation; it grants
// nothing, and signing still needs its own key admission. An operation with no
// start has no invocation to bind, so none runs; other Plans are unchanged.
func localRunFromEnvironment(plan *Plan, lookup func(string) string) (*Plan, error) {
	if plan.Environment.LocalPublication == nil {
		return plan, nil
	}
	raw := lookup(localRunStartedVariable)
	if raw == "" {
		return nil, e.New(e.CodeEngineCapability, "local publication profile operations require the start their local Run names in %s", localRunStartedVariable)
	}
	started, err := time.Parse(time.RFC3339Nano, raw)
	// The zero instant is how a Plan says it has no local Run.
	if err != nil || started.IsZero() {
		return nil, e.New(e.CodeUsage, "%s requires a nonzero RFC 3339 instant", localRunStartedVariable)
	}
	run := *plan
	run.localRun = started.UTC()
	return &run, nil
}

func planIndex(plan *Plan) (map[string]Node, map[string]Artifact) {
	nodes := make(map[string]Node, len(plan.Graph.Nodes))
	for _, node := range plan.Graph.Nodes {
		nodes[node.ID] = node
	}
	artifacts := make(map[string]Artifact, len(plan.Graph.Artifacts))
	for _, artifact := range plan.Graph.Artifacts {
		artifacts[artifact.ID] = artifact
	}
	return nodes, artifacts
}

func executeToolAcquire(ctx context.Context, node Node, output Artifact, stdout io.Writer) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, node.URL, nil)
	if err != nil {
		return e.Wrap(e.CodeInvalidCatalog, err, "creating tool request")
	}
	client := &http.Client{Timeout: 30 * time.Minute}
	if _, bounded := ctx.Deadline(); bounded {
		client.Timeout = 0
	}
	response, err := client.Do(request)
	if err != nil {
		return classifyContext(ctx, e.Wrap(e.CodeUnavailable, err, "downloading tool %s", node.ID))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return e.New(e.CodeUnavailable, "downloading tool %s returned HTTP %d", node.ID, response.StatusCode)
	}
	if response.ContentLength > maxFactoryToolBytes {
		return e.New(e.CodeVerifyFailed, "tool %s exceeds %d bytes", node.ID, maxFactoryToolBytes)
	}
	archive, err := os.CreateTemp("", "nvkr-factory-tool-*.tar.gz")
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "creating private tool archive")
	}
	archivePath := archive.Name()
	defer func() { _ = os.Remove(archivePath) }()
	defer func() { _ = archive.Close() }()
	hash := sha256.New()
	written, err := copyContext(ctx, io.MultiWriter(archive, hash), io.LimitReader(response.Body, maxFactoryToolBytes+1))
	if err != nil {
		return classifyContext(ctx, e.Wrap(e.CodeUnavailable, err, "reading tool %s", node.ID))
	}
	if written > maxFactoryToolBytes {
		return e.New(e.CodeVerifyFailed, "tool %s exceeds %d bytes", node.ID, maxFactoryToolBytes)
	}
	got := "sha256:" + hex.EncodeToString(hash.Sum(nil))
	if got != node.Digest {
		return e.New(e.CodeVerifyFailed, "tool %s archive digest %s does not match %s", node.ID, got, node.Digest)
	}
	// Official tools may publish one directly executable static binary instead of
	// wrapping it in an archive. The explicit raw format selects that shape; the
	// model validator separately requires equal transport and executable digests.
	if node.ToolFormat == ToolFormatRaw {
		if _, err := archive.Seek(0, io.SeekStart); err != nil {
			return e.Wrap(e.CodeInternal, err, "rewinding raw tool")
		}
		member, err := io.ReadAll(io.LimitReader(archive, maxFactoryToolBytes+1))
		if err != nil {
			return classifyContext(ctx, e.Wrap(e.CodeInternal, err, "reading raw tool"))
		}
		if int64(len(member)) > maxFactoryToolBytes {
			return e.New(e.CodeVerifyFailed, "tool %s exceeds %d bytes", node.ID, maxFactoryToolBytes)
		}
		if err := writeFactoryFile(ctx, output.Path, member, 0o555); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "acquired %s: raw executable %s\n", node.ID, node.ExecutableDigest)
		return nil
	}
	if node.ToolFormat != ToolFormatTarGzip {
		return e.New(e.CodeInvalidCatalog, "tool %s has unsupported format %q", node.ID, node.ToolFormat)
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return e.Wrap(e.CodeInternal, err, "rewinding tool archive")
	}
	member, err := releaseasset.SelectTarGzip(ctx, archive, node.Executable, releaseasset.Limits{
		ExecutableBytes: maxFactoryToolBytes, ExpandedBytes: maxFactoryToolExpandedBytes, Entries: maxFactoryToolEntries,
	})
	if err != nil {
		return err
	}
	if pipeline.FileDigest(member) != node.ExecutableDigest {
		return e.New(e.CodeVerifyFailed, "tool %s executable does not match %s", node.ID, node.ExecutableDigest)
	}
	if err := writeFactoryFile(ctx, output.Path, member, 0o555); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "acquired %s: archive %s, executable %s\n", node.ID, node.Digest, node.ExecutableDigest)
	return nil
}

type factoryObservation struct {
	SchemaVersion string                 `json:"schemaVersion"`
	Qualification EvidenceTier           `json:"qualification"`
	BuildDigest   string                 `json:"buildDigest"`
	BuildTarget   string                 `json:"buildTarget"`
	Inputs        []factoryObservedInput `json:"inputs"`
}

type factoryObservedInput struct {
	ArtifactID string `json:"artifactId"`
	Kind       string `json:"kind"`
	Digest     string `json:"digest"`
}

func executeObservation(ctx context.Context, plan *Plan, node Node, artifacts map[string]Artifact) error {
	if plan.hasCompiledDiskTarget(node.BuildTarget, artifacts) {
		return e.New(e.CodeEngineCapability,
			"disk terminal observation %q requires the local Run's held producer result", node.ID)
	}
	return executeObservationWithHeldDisk(ctx, plan, node, artifacts, nil)
}

func executeHeldDiskObservation(ctx context.Context, plan *Plan, node Node,
	artifacts map[string]Artifact, execution *LocalRunResult,
) error {
	if execution == nil || !plan.hasCompiledDiskTarget(node.BuildTarget, artifacts) {
		return e.New(e.CodeEngineCapability,
			"disk terminal observation %q requires an exact held producer result", node.ID)
	}
	return executeObservationWithHeldDisk(ctx, plan, node, artifacts, execution)
}

func executeObservationWithHeldDisk(ctx context.Context, plan *Plan, node Node,
	artifacts map[string]Artifact, execution *LocalRunResult,
) error {
	observation := factoryObservation{SchemaVersion: "nvkr.dev/factory-observation/v2", Qualification: TierStaticUnqualified, BuildTarget: node.BuildTarget}
	var diskObservation DiskPayloadObservation
	var diskResult pipeline.ArtifactResult
	for _, buildPlan := range plan.Builds {
		if buildPlan.Name == node.BuildTarget {
			observation.BuildDigest = buildPlan.BuildDigest
			visible := make(map[string]Artifact, len(node.Inputs))
			for _, id := range node.Inputs {
				visible[id] = artifacts[id]
			}
			if execution != nil {
				var expected LifecycleOutputPlan
				for _, output := range plan.LifecycleOutputs {
					if output.Name == node.BuildTarget && output.Kind == authored.OutputDiskImage {
						expected = output
					}
				}
				if expected.Name == "" {
					return e.New(e.CodePipelineDrift,
						"disk terminal observation %q has no lifecycle output binding", node.ID)
				}
				var err error
				diskObservation, diskResult, err = execution.inspectDiskLifecycleMetadata(ctx, plan, expected)
				if err != nil {
					return err
				}
			}
			for _, component := range buildPlan.Components {
				id := "artifact/" + buildPlan.Name + "/" + component
				input, ok := visible[id]
				if !ok || input.BuildTarget != buildPlan.Name || input.Component != component {
					return e.New(e.CodeVerifyFailed, "terminal output %q omits its exact producer bytes for %q", buildPlan.Name, component)
				}
				if execution != nil && component == diskObservation.Component {
					continue
				}
				if _, err := observeProducerPayload(ctx, plan, input, visible); err != nil {
					return err
				}
				if _, err := observeReleaseCompanions(ctx, plan, input, visible); err != nil {
					return err
				}
			}
		}
	}
	diskResultDigest := ""
	if execution != nil {
		raw, err := canonical.Marshal(diskResult)
		if err != nil {
			return err
		}
		diskResultDigest = pipeline.FileDigest(raw)
	}
	diskPayloadInputs, diskResultInputs := 0, 0
	for _, input := range node.Inputs {
		artifact := artifacts[input]
		digest := ""
		if execution != nil && artifact.Component == diskObservation.Component {
			switch artifact.Kind {
			case authored.OutputDiskImage:
				digest = diskObservation.Digest
				diskPayloadInputs++
			case "producer-result":
				digest = diskResultDigest
				diskResultInputs++
			default:
				return e.New(e.CodePipelineDrift,
					"disk terminal input %q has unexpected kind %q", input, artifact.Kind)
			}
		} else {
			var err error
			digest, err = digestFactoryPath(ctx, artifact.Path)
			if err != nil {
				return e.Wrap(e.CodeVerifyFailed, err, "observing factory input %s", input)
			}
		}
		observation.Inputs = append(observation.Inputs, factoryObservedInput{ArtifactID: input, Kind: artifact.Kind, Digest: digest})
	}
	if execution != nil && (diskPayloadInputs != 1 || diskResultInputs != 1) {
		return e.New(e.CodePipelineDrift,
			"disk terminal observation %q requires one held payload and producer result input", node.ID)
	}
	if observation.BuildDigest == "" {
		return e.New(e.CodePipelineDrift, "terminal node %q has no build digest", node.ID)
	}
	raw, err := canonical.Marshal(observation)
	if err != nil {
		return err
	}
	return writeFactoryFile(ctx, artifacts[node.Outputs[0]].Path, append(raw, '\n'), 0o644)
}

func executePublish(ctx context.Context, plan *Plan, node Node, artifacts map[string]Artifact, stdout io.Writer) error {
	if route, ok := preparedEvidenceRoute(plan, node); ok && stagedDiskRoute(plan, route.Name) {
		return executeStagedDiskPublish(ctx, plan, node, artifacts, stdout)
	}
	return executePublishWithAdmission(ctx, plan, node, artifacts, stdout, cistore.AdmitPublication)
}

func executePublishWithAdmission(ctx context.Context, plan *Plan, node Node, artifacts map[string]Artifact, stdout io.Writer,
	admit func(context.Context, string, []string, cistore.PublicationOptions) error,
) error {
	metadataOnlySigner := PerOutputPublication(plan) && node.Target != "release"
	expectedOutputs := 1
	if metadataOnlySigner {
		expectedOutputs = 2
	}
	expectedInputs := 1
	if _, prepared := preparedEvidenceRoute(plan, node); prepared {
		expectedInputs = 3
	}
	if len(node.Inputs) != expectedInputs || len(node.Outputs) != expectedOutputs {
		return e.New(e.CodePipelineDrift, "publish node %q has unexpected inputs or outputs", node.ID)
	}
	referenceOutput := artifacts[node.Outputs[0]]
	var metadataOutput Artifact
	if metadataOnlySigner {
		var err error
		referenceOutput, err = signNodeOutput(node, artifacts, "published-reference")
		if err != nil {
			return err
		}
		metadataOutput, err = signNodeOutput(node, artifacts, ArtifactSigningMetadata)
		if err != nil {
			return err
		}
	}
	target, err := runtimeTarget(plan, node.Target)
	if err != nil {
		return err
	}
	if target.Kind != TargetOCI {
		return e.New(e.CodeEngineCapability, "factory publication target kind %q has no remote adapter", target.Kind)
	}
	username, password := os.Getenv("NVKR_REGISTRY_USER"), os.Getenv("NVKR_CREDENTIAL")
	if target.CredentialRef != "" && (username == "" || password == "") {
		return e.New(e.CodeTrustPolicyMissing,
			"factory publication target %q requires its configured username and credential", node.Target)
	}
	admissionSource := artifacts[node.Inputs[0]].Path
	admittedControlsRoot := ""
	if route, prepared := preparedEvidenceRoute(plan, node); prepared {
		controls, err := signNodeInput(node, artifacts, ArtifactAttestedEvidenceMetadata)
		if err != nil {
			return err
		}
		inspection, err := delivery.InspectMetadata(ctx, controls.Path)
		if err != nil {
			return err
		}
		if err := admitEvidenceMetadata(plan, route, inspection); err != nil {
			return err
		}
		admissionSource = controls.Path
		admittedControlsRoot = inspection.RootDigest
	}
	// Admit credentials and every metadata-derived destination before consuming
	// the original preparation. Completion and Push both bind this exact root.
	allowPublicPackages := plan.Environment.Publication != nil && plan.Environment.Publication.AllowPublicPackages
	expectedRoot, err := admitGitHubPublication(ctx, target, allowPublicPackages, admissionSource, admit)
	if err != nil {
		return err
	}
	if admittedControlsRoot != "" {
		if expectedRoot != "" && expectedRoot != admittedControlsRoot {
			return e.New(e.CodeVerifyFailed, "attested controls changed between scope and publication privacy admission")
		}
		expectedRoot = admittedControlsRoot
	}
	source, err := completePublicationInput(ctx, plan, node, artifacts, productionOCISigner, expectedRoot)
	if err != nil {
		return err
	}
	if plan.Environment.Signing != nil && plan.Environment.Signing.Mode == SigningModeCosign && len(plan.LifecycleOutputs) > 0 {
		inspect := delivery.Inspect
		if PerOutputPublication(plan) && node.Target == "release" {
			inspect = delivery.InspectMetadata
		}
		inspection, err := inspect(ctx, source)
		if err != nil {
			return err
		}
		if err := delivery.RequireAttestedEvidence(inspection); err != nil {
			return err
		}
		if err := admitDevelopmentMetadata(plan, inspection); err != nil {
			return err
		}
	}
	push := func(ctx context.Context, source, ref string, options delivery.RegistryOptions) (string, error) {
		return delivery.PushWithOptions(ctx, source, ref, delivery.PushOptions{Registry: options, ImageTags: target.ImageTags, ExpectedRootDigest: expectedRoot})
	}
	if PerOutputPublication(plan) && node.Target == "release" {
		push = func(ctx context.Context, source, ref string, options delivery.RegistryOptions) (string, error) {
			return delivery.PushMetadataWithOptions(ctx, source, ref, delivery.PushOptions{Registry: options, ExpectedRootDigest: expectedRoot})
		}
	}
	ref, err := push(ctx, source, target.Ref, delivery.RegistryOptions{
		PlainHTTP: target.PlainHTTP, Anonymous: target.Anonymous, Username: username, Password: password,
	})
	if err != nil {
		return err
	}
	if metadataOnlySigner {
		at := strings.LastIndexByte(ref, '@')
		if at < 0 || ref[:at] != target.Ref {
			return e.New(e.CodeVerifyFailed, "published reference differs from planned metadata handoff")
		}
		if _, err := delivery.ExportMetadataWithExpectedRoot(ctx, source, metadataOutput.Path, ref[at+1:]); err != nil {
			return err
		}
	}
	if err := writeFactoryFile(ctx, referenceOutput.Path, []byte(ref+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Published immutable reference: %s\n", ref)
	return nil
}

type factoryTreeRow struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Mode   uint32 `json:"mode"`
	Digest string `json:"digest,omitempty"`
}

func digestFactoryPath(ctx context.Context, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode().IsRegular() {
		return digestFactoryFile(ctx, path)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a regular file or directory", path)
	}
	var rows []factoryTreeRow
	err = filepath.WalkDir(path, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(path, current)
		if err != nil || rel == "." {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		row := factoryTreeRow{Path: filepath.ToSlash(rel), Mode: uint32(info.Mode().Perm())}
		switch {
		case entry.IsDir():
			row.Kind = "directory"
		case info.Mode().IsRegular():
			row.Kind = "file"
			digest, err := digestFactoryFile(ctx, current)
			if err != nil {
				return err
			}
			row.Digest = digest
		default:
			return fmt.Errorf("tree contains unsupported entry %s", rel)
		}
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Path < rows[j].Path })
	return canonical.Digest(canonical.KindFactoryObservation, rows)
}

// Observing a digest does not require retaining an immutable copy of the file.
// The 64 GiB admission check uses the size seen at open. Hashing uses CopyContext
// to read to EOF under ctx, then rejects changes detected during the read.
func digestFactoryFile(ctx context.Context, path string) (string, error) {
	if ctx == nil {
		return "", e.New(e.CodeUsage, "factory file observation requires context")
	}
	if err := ctx.Err(); err != nil {
		return "", e.Wrap(e.CodeTimeout, err, "factory file observation canceled")
	}
	file, before, err := securepath.OpenRegular(path)
	if err != nil {
		return "", e.Wrap(e.CodeVerifyFailed, err, "opening factory file")
	}
	defer file.Close()
	if before.Size() < 0 || before.Size() > 64<<30 {
		return "", e.New(e.CodeVerifyFailed, "factory file exceeds its byte bound")
	}
	digest, _, _, err := ociclosure.HashOpenRegularContext(ctx, file, before)
	if err != nil {
		return "", classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "hashing factory file"))
	}
	return digest, nil
}

func writeFactoryFile(ctx context.Context, path string, raw []byte, mode os.FileMode) error {
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "writing factory output canceled")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return e.Wrap(e.CodeInternal, err, "creating factory output parent")
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".nvkr-factory-*")
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "creating factory output")
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(raw); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "publishing factory output canceled")
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return e.Wrap(e.CodeInternal, err, "publishing factory output")
	}
	directory, err := os.Open(filepath.Dir(path))
	if err == nil {
		err = directory.Sync()
		_ = directory.Close()
	}
	return err
}
