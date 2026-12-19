// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"fmt"
	"maps"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	yamlv3 "go.yaml.in/yaml/v3"
)

const githubCIStorageInput = "nvkr-ci-storage-write-token"
const githubCIReadInput = "nvkr-ci-storage-read-token"
const githubCIAlwaysInput = "nvkr-ci-always"

// Keep the generated upload budget within the serial locator acquisition bound.
const maxGitHubLocatorArtifacts = cistore.MaxGitHubLocatorArtifacts

const githubCIUploadCondition = "${{ always() && (inputs.nvkr-ci-always == 'true' || success()) }}"
const githubCIStoreCondition = "${{ always() && steps.directory.outcome == 'success' && (inputs.nvkr-ci-always == 'true' || success()) }}"
const githubCIIndexCondition = "${{ always() && steps.store.outcome == 'success' && steps.store.outputs.locator_path != '' && (inputs.nvkr-ci-always == 'true' || success()) }}"

type githubCITransfer struct{ upload, download, locators bool }

func githubCIUserEnvironment() map[string]string {
	return map[string]string{
		"NVKR_CI_STORAGE_READ_USER":  "${{ vars.NVKR_CI_STORAGE_READ_USER }}",
		"NVKR_CI_STORAGE_WRITE_USER": "${{ vars.NVKR_CI_STORAGE_WRITE_USER }}",
	}
}

// Composite action manifests cannot resolve the workflow-only vars context.
// Bind the public account names once in the entry workflow; only the leaf
// transfer command selects its account. Tokens remain explicit step inputs.
func admitGitHubCIUserEnvironment(plan *Plan, documents map[string]*yamlv3.Node, entry string) error {
	root := documents[entry].Content[0]
	expected := githubCIUserEnvironment()
	if plan.Environment.GitHubCarrier != "" {
		if githubYAMLField(root, "env") != nil {
			return e.New(e.CodeEngineCapability, "platform-token carrier requires no workflow account bindings")
		}
	} else if !githubInterfaceEnvironmentEqual(githubYAMLField(root, "env"), expected) {
		return e.New(e.CodeEngineCapability, "private transport requires its exact workflow account bindings")
	}
	var visit func(*yamlv3.Node) error
	visit = func(node *yamlv3.Node) error {
		if node != root {
			for key := range expected {
				if githubYAMLField(githubYAMLField(node, "env"), key) != nil {
					return e.New(e.CodeEngineCapability, "private transport account binding must not be overridden below workflow scope")
				}
			}
		}
		for _, child := range node.Content {
			if err := visit(child); err != nil {
				return err
			}
		}
		return nil
	}
	for _, name := range sortedKeys(documents) {
		if err := visit(documents[name]); err != nil {
			return err
		}
	}
	return nil
}

// Credentials remain explicit transfer inputs under either profile. Complete
// sequence sharing compares their bindings before sharing executable steps.
func githubCISequenceArgumentLength(plan *Plan, node *yamlv3.Node) int {
	length := githubYAMLLength(node)
	for _, key := range []string{githubCIReadInput, githubCIStorageInput} {
		if githubYAMLValue(node, key) == githubCICredentialFor(plan, key, true) {
			length -= 2
		}
	}
	return length
}

func githubCICredential(input string, caller bool) string {
	if !caller {
		return "${{ inputs." + input + " }}"
	}
	if input == githubCIReadInput {
		return "${{ secrets.NVKR_CI_STORAGE_READ_TOKEN }}"
	}
	return "${{ secrets.NVKR_CI_STORAGE_WRITE_TOKEN }}"
}

func githubCICredentialFor(plan *Plan, input string, caller bool) string {
	if caller && plan.Environment.GitHubCarrier != "" {
		return "${{ github.token }}"
	}
	return githubCICredential(input, caller)
}

func (t githubCITransfer) inputs() []string {
	var result []string
	if t.download {
		result = append(result, githubCIReadInput)
	}
	if t.upload {
		result = append(result, githubCIStorageInput)
	}
	return result
}

// githubStagePermissions is the union of its operations' token scopes. A job
// holds one token, so authority grouping keeps producers out of any job whose
// union includes release authority.
func githubStagePermissions(plan *Plan, stage githubStage) (map[string]string, error) {
	var permissions map[string]string
	grant := func(scopes map[string]string) {
		for name, access := range scopes {
			if permissions == nil {
				permissions = map[string]string{}
			}
			if permissions[name] != "write" {
				permissions[name] = access
			}
		}
	}
	for _, node := range stage.Nodes {
		scopes, err := githubNodePermissions(plan, node)
		if err != nil {
			return nil, err
		}
		grant(scopes)
	}
	if len(githubStagePrivateImages(plan, stage)) > 0 {
		grant(map[string]string{"contents": "read"})
	}
	return permissions, nil
}

func githubNodePermissions(plan *Plan, node Node) (map[string]string, error) {
	if signFamilyNode(node.Kind) {
		if plan.Environment.Signing == nil {
			return nil, e.New(e.CodeTrustPolicyMissing, "GitHub node %q signs without a delivery signing profile", node.ID)
		}
		return githubSigningPermissionsFor(plan, node.Kind), nil
	}
	if node.Kind == NodePublish {
		permissions := map[string]string{"contents": "read"}
		if IsObjectPublicationNode(plan, node.ID) {
			permissions["id-token"] = "write"
			if strings.HasPrefix(plan.Targets["release"].Ref, "ghcr.io/") && !githubScopedPublication(plan) {
				permissions["packages"] = "read"
			}
			return permissions, nil
		}
		target := plan.Targets[node.Target]
		if target.CredentialRef != "" && strings.HasPrefix(target.Ref, "ghcr.io/") && !githubScopedPublication(plan) {
			permissions["packages"] = "write"
		}
		return permissions, nil
	}
	return nil, nil
}

func githubFinalizerPermissions(plan *Plan) map[string]string {
	if PerOutputPublication(plan) {
		permissions := map[string]string{"contents": "read"}
		if !githubScopedPublication(plan) {
			permissions["packages"] = "read"
		}
		return permissions
	}
	if GitHubDiskBuildOnly(plan) {
		return map[string]string{"contents": "read"}
	}
	return nil
}

func writeGitHubPermissions(out *bytes.Buffer, permissions map[string]string) {
	if permissions == nil {
		return
	}
	fmt.Fprintln(out, "    permissions:")
	for _, name := range sortedKeys(permissions) {
		fmt.Fprintf(out, "      %s: %s\n", name, permissions[name])
	}
}

func githubCITransferPath(plan *Plan, mode string) string {
	return githubActionsDirectoryFor(plan) + "ci-" + mode
}

func githubCITransferMode(plan *Plan, uses string) string {
	for _, mode := range []string{"upload", "download", "bootstrap-download"} {
		if uses == "./"+githubCITransferPath(plan, mode) {
			return mode
		}
	}
	return ""
}

// Published helpers are acquired outside the consumer module and checked against
// the generator's exact release pin before building a private source copy.
const githubCIPublishedSourceShell = `cd "$cache"
download -json %[1]s > module.json
cat > module-pin.go <<'GO'
` + githubCIModulePinGo + `GO
directory=$(GOPROXY=off GOSUMDB=off go run module-pin.go %[2]s %[3]s %[4]s < module.json)
cp -R -- "$directory" "$cache/source"
cd "$cache/source"
`

// go list -m omits Sum outside a main module, even after download. Decode the
// download result with the already-required Go toolchain, without dependencies.
const githubCIModulePinGo = `package main

import (
 "bytes"
 "encoding/json"
 "fmt"
 "io"
 "os"
 "path/filepath"
 "strings"
)

func main() {
 fail := func() { fmt.Fprintln(os.Stderr, "published runner module does not match its pin"); os.Exit(1) }
 if len(os.Args) != 4 { fail() }
 decoder := json.NewDecoder(os.Stdin)
 token, err := decoder.Token()
 if err != nil || token != json.Delim('{') { fail() }
 fields := map[string]json.RawMessage{}
 for decoder.More() {
  token, err := decoder.Token()
  if err != nil { fail() }
  key, ok := token.(string)
  if !ok { fail() }
  if _, duplicate := fields[key]; duplicate { fail() }
  var value json.RawMessage
  if decoder.Decode(&value) != nil || !unique(value) { fail() }
  fields[key] = value
 }
 if token, err = decoder.Token(); err != nil || token != json.Delim('}') { fail() }
 if _, err = decoder.Token(); err != io.EOF { fail() }
 for i, key := range []string{"Path", "Version", "Sum"} {
  var value string
  if json.Unmarshal(fields[key], &value) != nil || value != os.Args[i+1] { fail() }
 }
 var directory string
 if json.Unmarshal(fields["Dir"], &directory) != nil || !filepath.IsAbs(directory) || strings.ContainsAny(directory, "\x00\r\n") { fail() }
 fmt.Fprintln(os.Stderr, "Building NVKR transport helper from " + strings.Join(os.Args[1:], " "))
 fmt.Print(directory)
}

// RawMessage is already valid JSON; also reject duplicate keys in metadata.
func unique(raw json.RawMessage) bool {
 decoder := json.NewDecoder(bytes.NewReader(raw))
 token, _ := decoder.Token()
 if token != json.Delim('{') && token != json.Delim('[') { return true }
 keys := map[string]bool{}
 for decoder.More() {
  if token == json.Delim('{') {
   key, err := decoder.Token()
   if err != nil || keys[key.(string)] { return false }
   keys[key.(string)] = true
  }
  var value json.RawMessage
  if decoder.Decode(&value) != nil || !unique(value) { return false }
 }
 return true
}
`

// One coreutils timeout bounds dependency retries and the single offline build.
// Only the fixed allow-list reaches Go; caches belong to this invocation.
func githubCIBootstrapBuildCommand(linker string, release githubRunnerRelease) string {
	publishedSource := ""
	if release.Version != "" {
		publishedSource = fmt.Sprintf(githubCIPublishedSourceShell, shellQuote(githubRunnerModule+"@"+release.Version), shellQuote(githubRunnerModule), shellQuote(release.Version), shellQuote(release.Sum))
	}
	return fmt.Sprintf(`set +x +v
set -eu
if [[ "${RUNNER_TEMP:-}" != /* ]] || [ ! -d "$RUNNER_TEMP" ] || ! command -v go >/dev/null 2>&1 || ! command -v timeout >/dev/null 2>&1; then
  printf '%[1]s: private bootstrap requires a runner temporary directory, Go and timeout\n' >&2
  exit %[2]d
fi
cache=$(mktemp -d "$RUNNER_TEMP/nvkr-ci-bootstrap-XXXXXXXX") || {
  printf '%[6]s: private bootstrap acquisition, compilation or cache cleanup failed\n' >&2
  exit %[7]d
}
cleanup() { chmod -R u+w "$cache" && rm -rf -- "$cache"; }
trap 'cleanup || { printf "%%s\n" "%[6]s: private bootstrap acquisition, compilation or cache cleanup failed" >&2; exit %[7]d; }' EXIT
canceled=0 child=''
cancel() { canceled=1; if [ -n "$child" ]; then kill -TERM "$child" 2>/dev/null || :; fi; }
trap cancel INT TERM
env -i PATH="$PATH" HOME="${HOME:-}" ${TMPDIR+TMPDIR="$TMPDIR"} ${GOROOT+GOROOT="$GOROOT"} \
  CGO_ENABLED=0 GOTOOLCHAIN=local GOENV=off GOWORK=off GOCACHE="$cache/build" GOMODCACHE="$cache/modules" \
  timeout --kill-after=5s 900s bash -eu -s -- "$cache" "$PWD/.nvkr/ci-bootstrap/nvkr-exec" %[3]s <<'SH' &
cache=$1 output=$2 linker=$3
# Keep the group leader alive until timeout escalates, even if Go exits on TERM.
trap 'sleep 10' INT TERM
download() {
  for attempt in 1 2 3; do
    if go mod download "$@" </dev/null > "$cache/download.json"; then cat "$cache/download.json"; return 0; fi
  done
  return 1
}
%[8]sregular_manifest() { [ ! -L "$1" ] && [ -f "$1" ] && [ "$(wc -c < "$1")" -le 4194304 ]; }
mkdir "$cache/inputs" "$cache/original"
for name in go.mod go.sum; do
  regular_manifest "$name"
  cp "$name" "$cache/original/$name"
  chmod 400 "$cache/original/$name"
  cp "$name" "$cache/inputs/$name"
done
check_manifests() {
  for name in go.mod go.sum; do
    regular_manifest "$name" && regular_manifest "$cache/inputs/$name" || return 1
    cmp "$cache/original/$name" "$name" && cmp "$cache/original/$name" "$cache/inputs/$name" || return 1
  done
}
modfile="-modfile=$cache/inputs/go.mod"
download "$modfile"
check_manifests
mkdir -p "${output%%/*}"
GOPROXY=off GOSUMDB=off go build -mod=readonly "$modfile" -trimpath -ldflags "$linker" -o "$output" ./cmd/nvkr </dev/null || exit 1
check_manifests
SH
child=$!
if [ "$canceled" -eq 1 ]; then cancel; fi
result=0
while :; do
  wait "$child" && { result=0; break; } || result=$?
  # A trap interrupts wait; retain caches and wait again until timeout exits.
  if [ "$canceled" -eq 0 ] || ! kill -0 "$child" 2>/dev/null; then break; fi
done
child=''
if ! cleanup && ! cleanup; then result=1; fi
trap - EXIT
if [ "$canceled" -eq 1 ]; then result=143; fi
case "$result" in
  0) ;;
  124|137|143|130) printf '%[4]s: private bootstrap acquisition or compilation canceled or timed out\n' >&2; exit %[5]d ;;
  *) printf '%[6]s: private bootstrap acquisition, compilation or cache cleanup failed\n' >&2; exit %[7]d ;;
esac`, e.CodeEngineCapability, e.ExitCode(e.New(e.CodeEngineCapability, "")), shellQuote(linker),
		e.CodeTimeout, e.ExitCode(e.New(e.CodeTimeout, "")), e.CodeBuildFailed, e.ExitCode(e.New(e.CodeBuildFailed, "")),
		publishedSource)
}

func githubCITransferTemplates(plan *Plan, actions githubActionRefs) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, mode := range []string{"upload", "download", "bootstrap-download"} {
		credentialInput := githubCIReadInput
		if mode == "upload" {
			credentialInput = githubCIStorageInput
		}
		description := "Dedicated private CI storage credential, scoped only to transfer steps"
		if plan.Environment.GitHubCarrier != "" {
			description = "Job token, forwarded only to carrier transfer steps"
		}
		inputs := githubYAMLMap(credentialInput, githubActionInput(description))
		if mode == "upload" {
			githubYAMLSet(inputs, githubCIAlwaysInput, githubYAMLMap("description", githubYAMLString("Preserve the caller's admitted always-run upload through cancellation"), "required", &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!bool", Value: "false"}, "default", githubYAMLString("false")))
		}
		fields := []string{"name", "path", "pattern", "merge-multiple", "if-no-files-found", "include-hidden-files", "retention-days", "run-id", "attempt"}
		if mode == "bootstrap-download" {
			fields = []string{"name", "path"}
		}
		for _, field := range fields {
			githubYAMLSet(inputs, field, githubYAMLMap("description", githubYAMLString("Original generated transport setting "+field), "required", &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!bool", Value: "false"}))
		}
		if mode == "download" {
			githubYAMLSet(inputs, githubCIRestoreStageInput, githubYAMLMap("description", githubYAMLString("Exact Plan stage whose carriers are streamed into their final roots"), "required", &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!bool", Value: "false"}))
		}
		steps := &yamlv3.Node{Kind: yamlv3.SequenceNode, Tag: "!!seq"}
		if mode != "bootstrap-download" {
			steps.Content = append(steps.Content, githubYAMLMap("name", githubYAMLString("Create a fresh locator directory"), "id", githubYAMLString("directory"), "shell", githubYAMLString("bash"), "run", githubYAMLString("set -eu\ndirectory=$(mktemp -d \"$RUNNER_TEMP/nvkr-ci-index.XXXXXX\")\nprintf 'path=%s\\n' \"$directory\" >> \"$GITHUB_OUTPUT\"")))
		}
		var env *yamlv3.Node
		if plan.Environment.GitHubCarrier != "" {
			env = githubYAMLMap("NVKR_CI_CARRIER_TOKEN", githubYAMLString("${{ inputs."+credentialInput+" }}"),
				"NVKR_CI_REPOSITORY_TOKEN", githubYAMLString("${{ github.token }}"),
				"NVKR_CI_CARRIER_USER", githubYAMLString("${{ github.actor }}"),
				"NVKR_CI_CARRIER_PROFILE", githubYAMLString(plan.Environment.GitHubCarrier))
		} else {
			username := "${{ env.NVKR_CI_STORAGE_READ_USER }}"
			if mode == "upload" {
				username = "${{ env.NVKR_CI_STORAGE_WRITE_USER }}"
			}
			env = githubYAMLMap("NVKR_CI_STORAGE_TOKEN", githubYAMLString("${{ inputs."+credentialInput+" }}"), "NVKR_CI_REPOSITORY_TOKEN", githubYAMLString("${{ github.token }}"), "NVKR_CI_STORAGE_USER", githubYAMLString(username))
		}
		outputs := githubYAMLMap()
		switch mode {
		case "upload":
			githubYAMLSet(steps.Content[0], "if", githubYAMLString(githubCIUploadCondition))
			for _, field := range []struct{ env, input string }{{"NVKR_CI_NAME", "name"}, {"NVKR_CI_PATH", "path"}, {"NVKR_CI_MISSING", "if-no-files-found"}, {"NVKR_CI_HIDDEN", "include-hidden-files"}} {
				githubYAMLSet(env, field.env, githubYAMLString("${{ inputs."+field.input+" }}"))
			}
			githubYAMLSet(env, "NVKR_CI_INDEX", githubYAMLString("${{ steps.directory.outputs.path }}"))
			steps.Content = append(steps.Content, githubYAMLMap("name", githubYAMLString("Admit public metadata or store private payload"), "id", githubYAMLString("store"), "if", githubYAMLString(githubCIStoreCondition), "shell", githubYAMLString("bash"), "env", env, "run", githubYAMLString("set -eu\n./nvkr-exec factory github ci-upload --plan "+shellQuote(githubLayoutFor(plan).planPath)+" --name \"$NVKR_CI_NAME\" --path \"$NVKR_CI_PATH\" --if-no-files-found \"${NVKR_CI_MISSING:-error}\" --include-hidden-files=\"${NVKR_CI_HIDDEN:-false}\" --out \"$NVKR_CI_INDEX\"")))
			steps.Content = append(steps.Content, githubYAMLMap("name", githubYAMLString("Upload validated metadata or private locator"), "id", githubYAMLString("index"), "if", githubYAMLString(githubCIIndexCondition), "uses", githubYAMLString(actions.Upload), "with", githubYAMLMap("name", githubYAMLString("${{ inputs.name }}"), "path", githubYAMLString("${{ steps.store.outputs.locator_path }}"), "include-hidden-files", githubYAMLString("true"), "if-no-files-found", githubYAMLString("error"), "retention-days", githubYAMLString(fmt.Sprintf("${{ inputs.retention-days || '%d' }}", plan.GitHubArtifactRetentionDays())))))
			for _, field := range []string{"artifact-id", "artifact-url", "artifact-digest"} {
				githubYAMLSet(outputs, field, githubYAMLMap("description", githubYAMLString("Locator index "+field), "value", githubYAMLString("${{ steps.index.outputs."+field+" }}")))
			}
			steps.Content = append(steps.Content, githubYAMLMap("name", githubYAMLString("Record private runner digests"), "id", githubYAMLString("pin"),
				"if", githubYAMLString("${{ success() && startsWith(inputs.name, 'nvkr-exec-') }}"),
				"env", githubYAMLMap("NVKR_CI_LOCATOR", githubYAMLString("${{ steps.store.outputs.locator_path }}"), "NVKR_CI_NAME", githubYAMLString("${{ inputs.name }}")),
				"shell", githubYAMLString("bash"), "run", githubYAMLString(githubRecordRunnerPin)))
			githubYAMLSet(outputs, "runner-pin", githubYAMLMap("description", githubYAMLString("Private runner manifest and executable SHA-256"), "value", githubYAMLString("${{ steps.pin.outputs.runner-pin }}")))
		case "bootstrap-download":
			githubYAMLSet(env, "NVKR_CI_NAME", githubYAMLString("${{ inputs.name }}"))
			// The pull refuses any path other than the fixed destination it writes.
			githubYAMLSet(env, "NVKR_CI_PATH", githubYAMLString("${{ inputs.path }}"))
			steps.Content = []*yamlv3.Node{githubYAMLMap("name", githubYAMLString("Pull and verify private NVKR runner"), "shell", githubYAMLString("bash"), "env", env, "run", githubYAMLString(githubPullRunnerCommand(plan)))}
			githubYAMLSet(outputs, "download-path", githubYAMLMap("description", githubYAMLString("Verified runner destination"), "value", githubYAMLString(githubHelperDownloadPath(plan))))
		case "download":
			githubYAMLSet(env, "NVKR_CI_INDEX", githubYAMLString("${{ steps.directory.outputs.path }}"))
			githubYAMLSet(env, "NVKR_CI_DESTINATION", githubYAMLString("${{ inputs.path }}"))
			githubYAMLSet(env, "NVKR_CI_RUN", githubYAMLString("${{ inputs.run-id }}"))
			githubYAMLSet(env, "NVKR_CI_ATTEMPT", githubYAMLString("${{ inputs.attempt }}"))
			helper := "./nvkr-exec"
			locatorEnv := githubYAMLMap("NVKR_CI_REPOSITORY_TOKEN", githubYAMLString("${{ github.token }}"),
				"NVKR_CI_INDEX", githubYAMLString("${{ steps.directory.outputs.path }}"),
				"NVKR_CI_NAME", githubYAMLString("${{ inputs.name }}"), "NVKR_CI_PATTERN", githubYAMLString("${{ inputs.pattern }}"),
				"NVKR_CI_MERGE", githubYAMLString("${{ inputs.merge-multiple || 'false' }}"),
				"NVKR_CI_RUN", githubYAMLString("${{ inputs.run-id }}"), "NVKR_CI_ATTEMPT", githubYAMLString("${{ inputs.attempt }}"))
			locatorCommand := "exec " + helper + " factory github ci-fetch-locators --index-dir \"$NVKR_CI_INDEX\" --name \"$NVKR_CI_NAME\" --pattern \"$NVKR_CI_PATTERN\" --merge-multiple=\"$NVKR_CI_MERGE\" --run-id \"$NVKR_CI_RUN\" --attempt \"$NVKR_CI_ATTEMPT\""
			// The Environment enables reuse only for implicit current-Run reads.
			// Explicit cross-Run consumers stay exact; both hosted lanes allow retries.
			retrySetup := "set -eu\nallow_earlier=true\nif [ -n \"$NVKR_CI_RUN\" ]; then allow_earlier=false; fi\n"
			retryPolicy := " --allow-earlier-attempts=\"$allow_earlier\""
			locatorCommand = retrySetup + locatorCommand + retryPolicy
			steps.Content = append(steps.Content, githubYAMLMap("name", githubYAMLString("Download metadata and private locators"), "shell", githubYAMLString("bash"), "env", locatorEnv, "run", githubYAMLString(locatorCommand)))
			download := helper + " factory github ci-download --index-dir \"$NVKR_CI_INDEX\" --destination \"${NVKR_CI_DESTINATION:-.}\" --run-id \"$NVKR_CI_RUN\" --attempt \"$NVKR_CI_ATTEMPT\""
			download += retryPolicy
			command := retrySetup
			githubYAMLSet(env, "NVKR_CI_STAGE", githubYAMLString("${{ inputs."+githubCIRestoreStageInput+" }}"))
			command += "if [ -n \"$NVKR_CI_STAGE\" ]; then\n  exec " + download + " --plan " + shellQuote(githubLayoutFor(plan).planPath) + " --stage \"$NVKR_CI_STAGE\"\nfi\n"
			command += "exec " + download
			steps.Content = append(steps.Content, githubYAMLMap("name", githubYAMLString("Restore metadata and private payloads"), "shell", githubYAMLString("bash"), "env", env, "run", githubYAMLString(command)))
			githubYAMLSet(outputs, "download-path", githubYAMLMap("description", githubYAMLString("Requested private transfer destination"), "value", githubYAMLString("${{ inputs.path }}")))
		}
		document := githubYAMLMap("name", githubYAMLString("Private CI "+mode), "description", githubYAMLString("Generated split transport; Actions artifacts contain validated metadata or private-payload locators."), "inputs", inputs, "outputs", outputs, "runs", githubYAMLMap("using", githubYAMLString("composite"), "steps", steps))
		document.HeadComment = "SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.\nSPDX-License-Identifier: Apache-2.0\n\nGENERATED BY nvkr run generate — DO NOT EDIT"
		raw, err := encodeGitHubYAML(document)
		if err != nil {
			return nil, err
		}
		files[githubCITransferPath(plan, mode)+"/action.yml"] = raw
	}
	return files, nil
}

func githubCIActionDocuments(plan *Plan, workflow []byte, files map[string][]byte) (map[string]*yamlv3.Node, error) {
	documents := map[string]*yamlv3.Node{}
	all := maps.Clone(files)
	all[githubLayoutFor(plan).workflowPath] = workflow
	for name, raw := range all {
		if name != githubLayoutFor(plan).workflowPath && !strings.HasSuffix(name, "/action.yml") {
			continue
		}
		var document yamlv3.Node
		if err := yamlv3.Unmarshal(raw, &document); err != nil || len(document.Content) != 1 {
			return nil, e.New(e.CodePipelineDrift, "private transport requires a valid generated YAML member %s", name)
		}
		resolved, err := githubResolveAliases(&document, map[*yamlv3.Node]bool{})
		if err != nil {
			return nil, err
		}
		documents[name] = resolved
	}
	return documents, nil
}

func githubCIWalkSteps(node *yamlv3.Node, visit func(*yamlv3.Node) error) error {
	if node == nil {
		return nil
	}
	if node.Kind == yamlv3.MappingNode && githubYAMLField(node, "uses") != nil {
		return visit(node)
	}
	for _, child := range node.Content {
		if err := githubCIWalkSteps(child, visit); err != nil {
			return err
		}
	}
	return nil
}

func githubCIJobTransfers(plan *Plan, node *yamlv3.Node, documents map[string]*yamlv3.Node, active map[string]bool) (githubCITransfer, error) {
	var result githubCITransfer
	err := githubCIWalkSteps(node, func(step *yamlv3.Node) error {
		uses := githubYAMLValue(step, "uses")
		if mode := githubCITransferMode(plan, uses); mode != "" {
			result.upload = result.upload || mode == "upload"
			result.download = result.download || mode != "upload"
			result.locators = result.locators || mode == "download"
			return nil
		}
		if !strings.HasPrefix(uses, "./") {
			return nil
		}
		name := strings.TrimPrefix(uses, "./") + "/action.yml"
		if active[name] || documents[name] == nil {
			return e.New(e.CodePipelineDrift, "private transfer references missing or recursive action %s", name)
		}
		active[name] = true
		inner, err := githubCIJobTransfers(plan, documents[name], documents, active)
		delete(active, name)
		result.upload, result.download = result.upload || inner.upload, result.download || inner.download
		result.locators = result.locators || inner.locators
		return err
	})
	return result, err
}

func githubCIBasePermissions(plan *Plan) (map[string]map[string]string, error) {
	stages, _, err := githubStages(plan)
	if err != nil {
		return nil, err
	}
	permissions := map[string]map[string]string{githubFinalizerJobID: githubFinalizerPermissions(plan)}
	for _, export := range githubHostedReleaseExports(plan) {
		permissions[githubExportJobID(export.Name)] = githubExportPermissions(plan)
		if githubExportSeparatePush(plan, export) {
			permissions[githubExportPushJobID(export.Name)] = githubExportPushPermissions()
		}
	}
	for _, stage := range stages {
		permissions[stage.ID], err = githubStagePermissions(plan, stage)
		if err != nil {
			return nil, err
		}
	}
	return permissions, nil
}

func githubCISetPermissions(job *yamlv3.Node, permissions map[string]string) {
	if permissions == nil {
		githubYAMLRemove(job, "permissions")
		return
	}
	fields := githubYAMLMap()
	for _, key := range sortedKeys(permissions) {
		githubYAMLSet(fields, key, githubYAMLString(permissions[key]))
	}
	githubYAMLSet(job, "permissions", fields)
}

func githubCITransferPermissions(plan *Plan, base map[string]string, transfer githubCITransfer) map[string]string {
	platformToken := plan.Environment.GitHubCarrier != ""
	if !transfer.locators && (!platformToken || (!transfer.upload && !transfer.download)) {
		return base
	}
	permissions := maps.Clone(base)
	if permissions == nil {
		permissions = map[string]string{"contents": "read"}
	}
	if transfer.locators {
		permissions["actions"] = "read"
	}
	if platformToken {
		if transfer.upload {
			permissions["packages"] = "write"
		} else if permissions["packages"] != "write" {
			permissions["packages"] = "read"
		}
	}
	return permissions
}

// Project after logical action sharing. Each provider artifact becomes a locator
// index; no original payload path is forwarded to a provider upload action.
func privatizeGitHubTransfers(plan *Plan, workflow []byte, files map[string][]byte, actions githubActionRefs) ([]byte, map[string][]byte, error) {
	documents, err := githubCIActionDocuments(plan, workflow, files)
	if err != nil {
		return nil, nil, err
	}
	entry := githubLayoutFor(plan).workflowPath
	root := documents[entry].Content[0]
	if githubYAMLField(root, "env") != nil {
		return nil, nil, e.New(e.CodeEngineCapability, "private transport workflow account bindings conflict with an existing environment")
	}
	if plan.Environment.GitHubCarrier == "" {
		userEnvironment := githubYAMLMap()
		accounts := githubCIUserEnvironment()
		for _, key := range sortedKeys(accounts) {
			githubYAMLSet(userEnvironment, key, githubYAMLString(accounts[key]))
		}
		githubYAMLSet(root, "env", userEnvironment)
	}
	if err := admitGitHubCIUserEnvironment(plan, documents, entry); err != nil {
		return nil, nil, err
	}
	exempt := githubExportTransferExemptions(plan, documents[entry])
	for name, document := range documents {
		if err := githubCIWalkSteps(document, func(step *yamlv3.Node) error {
			if exempt[step] {
				return nil
			}
			mode := ""
			switch githubYAMLValue(step, "uses") {
			case actions.Upload:
				mode = "upload"
			case actions.Download:
				mode = "download"
				if githubYAMLValue(step, "name") == "Download NVKR runner" {
					mode = "bootstrap-download"
				}
			}
			if mode != "" {
				githubYAMLSet(step, "uses", githubYAMLString("./"+githubCITransferPath(plan, mode)))
				if mode == "upload" && githubYAMLValue(step, "if") == githubAlwaysCondition {
					with := githubYAMLField(step, "with")
					if with == nil {
						with = githubYAMLMap()
						githubYAMLSet(step, "with", with)
					}
					githubYAMLSet(with, githubCIAlwaysInput, githubYAMLString("true"))
				}
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
		if err := projectGitHubPrivateRestore(plan, name, document, false); err != nil {
			return nil, nil, err
		}
	}
	templates, err := githubCITransferTemplates(plan, actions)
	if err != nil {
		return nil, nil, err
	}
	for name, document := range documents {
		transfer, err := githubCIJobTransfers(plan, document, documents, map[string]bool{})
		if err != nil {
			return nil, nil, err
		}
		if name != entry && (transfer.upload || transfer.download) {
			inputs := githubYAMLField(document.Content[0], "inputs")
			if inputs == nil {
				inputs = githubYAMLMap()
				githubYAMLSet(document.Content[0], "inputs", inputs)
			}
			for _, key := range transfer.inputs() {
				if githubYAMLField(inputs, key) != nil {
					return nil, nil, e.New(e.CodeEngineCapability, "generated action conflicts with private transport input")
				}
				description := "Dedicated private CI credential, forwarded only to its transfer steps"
				if plan.Environment.GitHubCarrier != "" {
					description = "Job token, forwarded only to carrier transfer steps"
				}
				githubYAMLSet(inputs, key, githubActionInput(description))
			}
		}
		if err := githubCIWalkSteps(document, func(step *yamlv3.Node) error {
			selected, err := githubCIJobTransfers(plan, step, documents, map[string]bool{})
			if err != nil || (!selected.upload && !selected.download) {
				return err
			}
			with := githubYAMLField(step, "with")
			if with == nil {
				with = githubYAMLMap()
				githubYAMLSet(step, "with", with)
			}
			for _, key := range selected.inputs() {
				githubYAMLSet(with, key, githubYAMLString(githubCICredentialFor(plan, key, name == entry)))
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
	}
	jobs := githubYAMLField(documents[entry].Content[0], "jobs")
	for index := 1; index < len(jobs.Content); index += 2 {
		job := jobs.Content[index]
		transfer, err := githubCIJobTransfers(plan, job, documents, map[string]bool{})
		if err != nil {
			return nil, nil, err
		}
		var base map[string]string
		if node := githubYAMLField(job, "permissions"); node != nil {
			if err := node.Decode(&base); err != nil {
				return nil, nil, e.Wrap(e.CodePipelineDrift, err, "decode generated permission policy")
			}
		}
		githubCISetPermissions(job, githubCITransferPermissions(plan, base, transfer))
	}
	if err := projectGitHubRunnerPins(plan, documents, false); err != nil {
		return nil, nil, err
	}
	if err := anchorGitHubPreflight(plan, jobs, actions); err != nil {
		return nil, nil, err
	}
	result := maps.Clone(files)
	for name, document := range documents {
		raw, err := encodeGitHubYAML(document)
		if err != nil {
			return nil, nil, err
		}
		if name == entry {
			workflow = raw
		} else {
			result[name] = raw
		}
	}
	maps.Copy(result, templates)
	return workflow, result, nil
}

// Invert only exact generated private templates and credential/permission wiring
// for the existing logical validator. Final all-member regeneration additionally
// checks the actual executable projection, not just these restored descriptions.
func materializeGitHubPrivateTransfers(plan *Plan, workflow []byte, files map[string][]byte) ([]byte, map[string][]byte, error) {
	if !strings.Contains(string(workflow), githubCIStorageInput) && !strings.Contains(string(workflow), githubCIReadInput) {
		return workflow, files, nil
	}
	actions, err := resolveGitHubActions(plan.Actions)
	if err != nil {
		return nil, nil, err
	}
	templates, err := githubCITransferTemplates(plan, actions)
	if err != nil {
		return nil, nil, err
	}
	for name, expected := range templates {
		if !bytes.Equal(files[name], expected) {
			return nil, nil, e.New(e.CodeEngineCapability, "private transport template %s differs from its admitted implementation", name)
		}
	}
	documents, err := githubCIActionDocuments(plan, workflow, files)
	if err != nil {
		return nil, nil, err
	}
	entry := githubLayoutFor(plan).workflowPath
	if err := admitGitHubCIUserEnvironment(plan, documents, entry); err != nil {
		return nil, nil, err
	}
	githubYAMLRemove(documents[entry].Content[0], "env")
	if err := projectGitHubRunnerPins(plan, documents, true); err != nil {
		return nil, nil, err
	}
	basePermissions, err := githubCIBasePermissions(plan)
	if err != nil {
		return nil, nil, err
	}
	jobs := githubYAMLField(documents[entry].Content[0], "jobs")
	for index := 0; index < len(jobs.Content); index += 2 {
		id, job := jobs.Content[index].Value, jobs.Content[index+1]
		transfer, err := githubCIJobTransfers(plan, job, documents, map[string]bool{})
		if err != nil {
			return nil, nil, err
		}
		if !transfer.upload && !transfer.download {
			continue
		}
		var actual map[string]string
		if node := githubYAMLField(job, "permissions"); node != nil {
			if err := node.Decode(&actual); err != nil {
				return nil, nil, e.Wrap(e.CodeEngineCapability, err, "decode private transport permissions")
			}
		}
		base := basePermissions[id]
		if !maps.Equal(actual, githubCITransferPermissions(plan, base, transfer)) {
			return nil, nil, e.New(e.CodeEngineCapability, "job %s changes private transport permission scope", id)
		}
		githubCISetPermissions(job, base)
	}
	result := maps.Clone(files)
	for name, document := range documents {
		if _, template := templates[name]; template {
			delete(result, name)
			continue
		}
		if err := projectGitHubPrivateRestore(plan, name, document, true); err != nil {
			return nil, nil, err
		}
		if err := githubCIWalkSteps(document, func(step *yamlv3.Node) error {
			with := githubYAMLField(step, "with")
			mode := githubCITransferMode(plan, githubYAMLValue(step, "uses"))
			always := githubYAMLField(with, githubCIAlwaysInput)
			wantsAlways := mode == "upload" && githubYAMLValue(step, "if") == githubAlwaysCondition
			if wantsAlways {
				if always == nil || always.Kind != yamlv3.ScalarNode || always.Value != "true" {
					return e.New(e.CodeEngineCapability, "always-run private upload omits its exact cancellation binding")
				}
			} else if always != nil {
				return e.New(e.CodeEngineCapability, "private transfer changes its admitted cancellation behavior")
			}
			githubYAMLRemove(with, githubCIAlwaysInput)
			for _, key := range []string{githubCIReadInput, githubCIStorageInput} {
				token := githubYAMLField(with, key)
				if token == nil {
					if (mode == "upload" && key == githubCIStorageInput) || ((mode == "download" || mode == "bootstrap-download") && key == githubCIReadInput) {
						return e.New(e.CodeEngineCapability, "private transfer omits its explicit credential input")
					}
					continue
				}
				if token.Kind != yamlv3.ScalarNode || token.Value != githubCICredentialFor(plan, key, name == entry) {
					return e.New(e.CodeEngineCapability, "private transfer changes its fixed credential binding")
				}
				githubYAMLRemove(with, key)
			}
			if with != nil && len(with.Content) == 0 {
				githubYAMLRemove(step, "with")
			}
			if mode != "" {
				uses := actions.Download
				if mode == "upload" {
					uses = actions.Upload
				}
				githubYAMLSet(step, "uses", githubYAMLString(uses))
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
		inputs := githubYAMLField(document.Content[0], "inputs")
		if inputs != nil {
			githubYAMLRemove(inputs, githubCIStorageInput)
			githubYAMLRemove(inputs, githubCIReadInput)
		}
		if inputs != nil && len(inputs.Content) == 0 {
			githubYAMLRemove(document.Content[0], "inputs")
		}
		raw, err := encodeGitHubYAML(document)
		if err != nil {
			return nil, nil, err
		}
		if name == entry {
			workflow = raw
		} else {
			result[name] = raw
		}
	}
	return workflow, result, nil
}
