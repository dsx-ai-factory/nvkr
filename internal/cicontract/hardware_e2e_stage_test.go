// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// These contracts cover the script that stages a leg's controller, capi-provisioned and nvkectl
// inputs from the digests one target of the plan names. The container engine, `nvkr` and `timeout`
// are fakes on a PATH that holds nothing else the script could fall back to, so these tests prove
// what the script asks for and what it refuses. They do not prove that Docker, a registry or a
// hardware node accepts what it stages, and they do not run `nvkr release pull`: the fake answers
// with the result document the script reads, so the real command's output is not exercised here.

const (
	hardwareE2EStageTool    = "scripts/hardware-e2e-stage-inputs.sh"
	hardwareE2EStageVersion = hardwareE2EVersion
	hardwareE2EStageEnvSeed = "EXISTING=1\n"
)

// The fake engine records every call, then succeeds, fails or lies as the scenario says.
// FAKE_FAIL_VERB and FAKE_FAIL_MATCH fail one verb whose arguments contain the match.
// FAKE_OVERRIDE is "FORMAT-TOKEN|REFERENCE-SUBSTRING|OUTPUT" and replaces one inspect answer.
const hardwareE2EFakeDocker = `#!/usr/bin/env bash
printf 'docker %s\n' "$*" >>"$FAKE_LOG"
verb=$1
[[ $verb != image ]] || verb=$2
if [[ -n ${FAKE_FAIL_VERB:-} && $verb == "$FAKE_FAIL_VERB" && $* == *"${FAKE_FAIL_MATCH:-}"* ]]; then
  echo "fake docker: $verb failed" >&2
  exit 1
fi
case $1 in
  pull | tag | buildx) exit 0 ;;
  save)
    file='' tag=''
    shift
    while [[ $# -gt 0 ]]; do
      case $1 in
        -o) file=$2; shift 2 ;;
        --platform) shift 2 ;;
        *) tag=$1; shift ;;
      esac
    done
    if [[ -n ${FAKE_SAVE_EMPTY_MATCH:-} && $tag == *"$FAKE_SAVE_EMPTY_MATCH"* ]]; then
      : >"$file"
    else
      printf 'archive %s\n' "$tag" >"$file"
    fi
    exit 0 ;;
  image)
    format=$4 reference=$5
    case $format in
      *RepoDigests*) out="[\"$reference\"]" ;;
      *Architecture*) out=$FAKE_PLATFORM ;;
      *Labels*) out=$FAKE_LABEL ;;
      *) echo "fake docker: unexpected format $format" >&2; exit 64 ;;
    esac
    if [[ -n ${FAKE_OVERRIDE:-} ]]; then
      IFS='|' read -r token match value <<<"$FAKE_OVERRIDE"
      if [[ $format == *"$token"* && $reference == *"$match"* ]]; then out=$value; fi
    fi
    printf '%s\n' "$out"
    exit 0 ;;
esac
echo "fake docker: unexpected command $*" >&2
exit 64
`

// The fake timeout records the bound it was given and then runs the command, so a test can
// see that every external call the script makes is bounded.
const hardwareE2EFakeTimeout = `#!/usr/bin/env bash
printf 'timeout %s\n' "$*" >>"$FAKE_LOG"
while [[ $1 == --* ]]; do shift; done
shift
exec "$@"
`

// The fake nvkr records the pull it was asked for and writes, omits or links the binary as the scenario
// says. The binary it writes is a script that reports FAKE_CLI_VERSION, as `nvkectl version` would.
// FAKE_RESULT_EDIT is a jq filter applied to the result document, for a result that lies.
const hardwareE2EFakeNvkr = `#!/usr/bin/env bash
printf '%s %s\n' "$0" "$*" >>"$FAKE_LOG"
[[ $1 == release && $2 == pull ]] || { echo "fake nvkr: unexpected command $*" >&2; exit 64; }
shift 2
reference='' output='' out=''
while [[ $# -gt 0 ]]; do
  case $1 in
    --reference) reference=$2; shift 2 ;;
    --output) output=$2; shift 2 ;;
    --out) out=$2; shift 2 ;;
    --workspace | --timeout | --format | --ui) shift 2 ;;
    --no-color) shift ;;
    *) echo "fake nvkr: unexpected argument $1" >&2; exit 64 ;;
  esac
done
[[ ${FAKE_NVKR:-ok} != fail ]] || { echo "fake nvkr: pull failed" >&2; exit 1; }
mkdir -p "$out"
# An executable index, as the current Release publishes nvkectl: one aggregate digest, no platform of its own,
# and one file for every platform it requires at linux-ARCH/FILE. Each file says which platform it is for.
if [[ ${FAKE_LAYOUT:-native} == index ]]; then
  files='[]'
  for p in amd64 arm64; do
    mkdir -p "$out/linux-$p"
    f=$out/linux-$p/nvkectl-module-tags
    case ${FAKE_NVKR:-ok}:$p in
      "nofile:$FAKE_ARCH") ;;
      "symlink:$FAKE_ARCH") ln -s /etc/hosts "$f" ;;
      *) printf '#!/usr/bin/env bash\n# arch %s\necho "nvkectl %s (fake)"\n' "$p" "${FAKE_CLI_VERSION:-}" >"$f"; chmod 0755 "$f" ;;
    esac
    s=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
    if [[ -e $f || -L $f ]]; then
      s=$( (sha256sum "$f" 2>/dev/null || shasum -a 256 "$f" 2>/dev/null) | cut -d' ' -f1)
    fi
    files=$(jq -c --arg path "linux-$p/nvkectl-module-tags" --arg sha "sha256:$s" '. + [{path: $path, sha256: $sha}]' <<<"$files")
  done
  jq -n -c --arg ref "$reference" --arg out "$out" --arg name "$output" --arg digest "$FAKE_CLI_DIGEST" --argjson files "$files" '
    {schemaVersion: "nvkr.dev/release-pull-result/v1", reference: $ref, destination: $out,
     output: {name: $name, kind: "executable", digest: $digest, executableIndex: {requiredPlatforms: ["linux/amd64", "linux/arm64"]}},
     payload: "files", files: $files}' | jq -c "${FAKE_RESULT_EDIT:-.}"
  exit 0
fi
file=$out/nvkectl
case ${FAKE_NVKR:-ok} in
  nofile) ;;
  symlink) ln -s /etc/hosts "$file" ;;
  *)
    printf '#!/usr/bin/env bash\necho "nvkectl %s (fake)"\n' "${FAKE_CLI_VERSION:-}" >"$file"
    chmod 0755 "$file" ;;
esac
sha=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
if [[ -e $file || -L $file ]]; then
  sha=$( (sha256sum "$file" 2>/dev/null || shasum -a 256 "$file" 2>/dev/null) | cut -d' ' -f1)
fi
jq -n -c --arg ref "$reference" --arg out "$out" --arg name "$output" --arg arch "$FAKE_ARCH" --arg digest "$FAKE_CLI_DIGEST" --arg sha "sha256:$sha" '
  {schemaVersion: "nvkr.dev/release-pull-result/v1", reference: $ref, destination: $out,
   output: {name: $name, kind: "executable", os: "linux", arch: $arch, digest: $digest},
   payload: "files", files: [{path: "nvkectl", sha256: $sha}]}' | jq -c "${FAKE_RESULT_EDIT:-.}"
`

type hardwareE2EStageRun struct {
	t       *testing.T
	scratch string
	bin     string
	harness string
	plan    string
	subs    string
	nvkr    string
	inputs  string
	staged  string
	stepEnv string
	log     string
	arch    string
	index   int // the position of the leg's target in the plan
	target  string
	env     []string
	args    []string
}

// hardwareE2EStageBin builds the only directory the script's PATH holds: the fakes, and links to
// the few real tools it and the fakes need. A tool named in skip is left out.
func hardwareE2EStageBin(t *testing.T, dir string, skip []string) {
	t.Helper()
	fakes := map[string]string{"docker": hardwareE2EFakeDocker, "timeout": hardwareE2EFakeTimeout}
	for name, contents := range fakes {
		if !slices.Contains(skip, name) {
			hardwareE2EWriteExecutable(t, filepath.Join(dir, name), contents)
		}
	}
	for _, name := range []string{"bash", "jq", "cut", "rm", "mkdir", "ln", "mv", "chmod", "uname", "sha256sum", "shasum"} {
		if slices.Contains(skip, name) {
			continue
		}
		real, err := exec.LookPath(name)
		if err != nil {
			continue // a platform has one of the two digest tools, not both
		}
		if err := os.Symlink(real, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

var (
	hardwareE2EStageIntakeOnce sync.Once
	hardwareE2EStagePlanBytes  []byte
	hardwareE2EStageSubsBytes  []byte
)

// hardwareE2EStageIntake is the plan and record the real intake script writes for the synthetic
// fixtures. Every scenario edits its own copy, so the script runs once per test process.
func hardwareE2EStageIntake(t *testing.T) (plan, subs []byte) {
	t.Helper()
	hardwareE2EStageIntakeOnce.Do(func() {
		scratch, err := os.MkdirTemp("", "hardware-e2e-stage-intake-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(scratch)
		planFile := hardwareE2EWriteJSON(t, scratch, "plan.json", hardwareE2EValidationPlan())
		outputs := hardwareE2EWriteJSON(t, scratch, "outputs.json", hardwareE2EOutputs())
		if result := hardwareE2EIntake(t, planFile, outputs, filepath.Join(scratch, "out")); result.exit != 0 {
			t.Fatalf("plan intake: exit %d\n%s", result.exit, result.output)
		}
		hardwareE2EStagePlanBytes = []byte(hardwareE2EReadFile(t, filepath.Join(scratch, "out", "plan.json")))
		hardwareE2EStageSubsBytes = []byte(hardwareE2EReadFile(t, filepath.Join(scratch, "out", "substitutions.json")))
	})
	if len(hardwareE2EStagePlanBytes) == 0 || len(hardwareE2EStageSubsBytes) == 0 {
		t.Fatal("the plan and record could not be built")
	}
	return hardwareE2EStagePlanBytes, hardwareE2EStageSubsBytes
}

// hardwareE2ENewStageRun builds a leg's scratch directory with an accepted scenario: the harness
// pieces the script needs, the plan and record the real intake script writes for the synthetic
// fixtures, and an existing step environment file the script must append to without disturbing.
func hardwareE2ENewStageRun(t *testing.T, arch string, skip ...string) *hardwareE2EStageRun {
	t.Helper()
	scratch := t.TempDir()
	r := &hardwareE2EStageRun{
		t: t, scratch: scratch, arch: arch,
		bin:     filepath.Join(scratch, "bin"),
		harness: filepath.Join(scratch, "nvke"),
		plan:    filepath.Join(scratch, "sub", "plan.json"),
		subs:    filepath.Join(scratch, "sub", "substitutions.json"),
		nvkr:    filepath.Join(scratch, "nvkr-bin", "nvkr"),
		inputs:  filepath.Join(scratch, "site-inputs"),
		staged:  filepath.Join(scratch, "staged.json"),
		stepEnv: filepath.Join(scratch, "step-env"),
		log:     filepath.Join(scratch, "calls.log"),
		target:  hardwareE2ETargetID(arch),
	}
	if arch == "arm64" {
		r.index = 1
	}
	hardwareE2EStageBin(t, r.bin, skip)
	hardwareE2EWriteExecutable(t, r.nvkr, hardwareE2EFakeNvkr)
	if err := os.MkdirAll(filepath.Join(r.harness, "controller", "test", "fixtures"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.stepEnv, []byte(hardwareE2EStageEnvSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, subs := hardwareE2EStageIntake(t)
	if err := os.MkdirAll(filepath.Dir(r.plan), 0o700); err != nil {
		t.Fatal(err)
	}
	for filename, contents := range map[string][]byte{r.plan: plan, r.subs: subs} {
		if err := os.WriteFile(filename, contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, _, cli := r.refs()
	r.env = []string{
		"PATH=" + r.bin, "FAKE_LOG=" + r.log, "FAKE_PLATFORM=linux/" + arch, "FAKE_LABEL=" + hardwareE2EStageVersion,
		"FAKE_ARCH=" + arch, "FAKE_CLI_DIGEST=sha256:" + cli[strings.LastIndex(cli, "@sha256:")+len("@sha256:"):], "FAKE_CLI_VERSION=" + hardwareE2EStageVersion,
	}
	r.args = []string{
		"--harness", r.harness, "--plan", r.plan, "--target", r.target, "--substitutions", r.subs, "--nvkr", r.nvkr,
		"--inputs", r.inputs, "--staged", r.staged, "--step-env", r.stepEnv,
	}
	return r
}

func (r *hardwareE2EStageRun) run() hardwareE2EResult {
	r.t.Helper()
	return hardwareE2ERunEnv(r.t, r.env, hardwareE2EStageTool, r.args...)
}

// calls returns what the fakes recorded; a script that refused before any external work leaves none.
func (r *hardwareE2EStageRun) calls() []string {
	r.t.Helper()
	data, err := os.ReadFile(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// refs returns the references the leg's target carries.
func (r *hardwareE2EStageRun) refs() (controller, capi, cli string) {
	r.t.Helper()
	plan := hardwareE2EReadMap(r.t, r.plan)
	reference := func(slot string) string { return hardwareE2EComponent(plan, r.index, slot)["reference"].(string) }
	return reference("controller"), reference("capi-provisioned"), reference("cli-" + r.arch)
}

// cliOutput is the Release output the leg's nvkectl is pulled by: the name its reference carries.
func (r *hardwareE2EStageRun) cliOutput() string {
	_, _, cli := r.refs()
	repository, _, _ := strings.Cut(cli, "@")
	return repository[strings.LastIndex(repository, "/")+1:]
}

func (r *hardwareE2EStageRun) release() string {
	return hardwareE2EReadMap(r.t, r.plan)["release"].(map[string]any)["reference"].(string)
}

func hardwareE2ERequireCall(t *testing.T, calls []string, want string) {
	t.Helper()
	if !slices.Contains(calls, want) {
		t.Errorf("no call %q in:\n%s", want, strings.Join(calls, "\n"))
	}
}

type hardwareE2EStagedRecord struct {
	Schema                 string            `json:"schema"`
	Arch                   string            `json:"arch"`
	Target                 string            `json:"target"`
	ControllerVersionCheck string            `json:"controllerVersionCheck"`
	CLIVersionCheck        string            `json:"cliVersionCheck"`
	Files                  map[string]string `json:"files"`
	ImagePrefix            string            `json:"imagePrefix"`
	PulledByDigest         map[string]string `json:"pulledByDigest"`
	NotNvkrBuilt           []string          `json:"notNvkrBuilt"`
}

func hardwareE2EReadStaged(t *testing.T, filename string) hardwareE2EStagedRecord {
	t.Helper()
	var record hardwareE2EStagedRecord
	if err := json.Unmarshal([]byte(hardwareE2EReadFile(t, filename)), &record); err != nil {
		t.Fatalf("decode %s: %v", filename, err)
	}
	return record
}

// hardwareE2EStageCanRunNvkectl is whether the host is the leg's platform, the one case where the script
// runs the staged binary and can say what it reports.
func hardwareE2EStageCanRunNvkectl(arch string) bool {
	return runtime.GOOS == "linux" && runtime.GOARCH == arch
}

// hardwareE2EStageEditPlan edits the plan and rewrites the record's digest of it, so the edit reaches the
// script's own checks and not only the check that the plan is the one the record names.
func hardwareE2EStageEditPlan(edit func(plan map[string]any)) func(*testing.T, *hardwareE2EStageRun) {
	return func(t *testing.T, r *hardwareE2EStageRun) {
		t.Helper()
		hardwareE2EEditJSON(t, r.plan, edit)
		hardwareE2EEditJSON(t, r.subs, func(record map[string]any) {
			record["plan"].(map[string]any)["sha256"] = hardwareE2ESHA256([]byte(hardwareE2EReadFile(t, r.plan)))
		})
	}
}

func hardwareE2EStageEditComponent(slot string, edit func(component map[string]any)) func(*testing.T, *hardwareE2EStageRun) {
	return func(t *testing.T, r *hardwareE2EStageRun) {
		t.Helper()
		hardwareE2EStageEditPlan(func(plan map[string]any) { edit(hardwareE2EComponent(plan, r.index, slot)) })(t, r)
	}
}

// The staged record names the leg's node image as not NVKR-built unless the substitution record gives
// that image an NVKR release as its source. Any other kind, an unknown one and a missing one all count as
// not NVKR-built, and another architecture's image says nothing about this leg's.
func TestHardwareE2EStageInputsNamesTheNodeImageAsNotNvkrBuiltUnlessItIsAnNvkrRelease(t *testing.T) {
	notBuilt := []string{"deploy-path", "imager-efi", "node-image", "site-profiles"}
	built := []string{"deploy-path", "imager-efi", "site-profiles"}
	ciRun := func(replacement map[string]any) {
		replacement["source"] = map[string]any{"kind": "ci-run", "reference": "https://ci.example.test/runs/9001", "version": hardwareE2EVersion}
	}
	cases := []struct {
		name string
		edit func(own bool, replacement map[string]any)
		want []string
	}{
		{"an NVKR release", func(bool, map[string]any) {}, built},
		{"another CI run", func(own bool, r map[string]any) {
			if own {
				ciRun(r)
			}
		}, notBuilt},
		{"a source of a kind it does not know", func(own bool, r map[string]any) {
			if own {
				r["source"].(map[string]any)["kind"] = "docker-hub"
			}
		}, notBuilt},
		{"a source with no kind", func(own bool, r map[string]any) {
			if own {
				delete(r["source"].(map[string]any), "kind")
			}
		}, notBuilt},
		{"no source", func(own bool, r map[string]any) {
			if own {
				delete(r, "source")
			}
		}, notBuilt},
		{"another CI run for the other architecture only", func(own bool, r map[string]any) {
			if !own {
				ciRun(r)
			}
		}, built},
	}
	for _, arch := range []string{"amd64", "arm64"} {
		for _, tc := range cases {
			t.Run(arch+"/"+tc.name, func(t *testing.T) {
				r := hardwareE2ENewStageRun(t, arch)
				hardwareE2EEditJSON(t, r.subs, func(record map[string]any) {
					for _, entry := range record["replaced"].([]any) {
						replacement := entry.(map[string]any)
						tc.edit(replacement["slot"] == "os-image-"+arch, replacement)
					}
				})
				if result := r.run(); result.exit != 0 {
					t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
				}
				if got := hardwareE2EReadStaged(t, r.staged).NotNvkrBuilt; !slices.Equal(got, tc.want) {
					t.Errorf("notNvkrBuilt = %v, want %v", got, tc.want)
				}
			})
		}
	}
}

// The current Release publishes nvkectl as an executable index: one digest for every platform's executable. The leg
// stages the file of its own architecture, hashes it itself, and leaves the other platform's file behind.
func TestHardwareE2EStageInputsStagesTheLegsOwnFileFromAnExecutableIndex(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			r := hardwareE2ENewStageRun(t, arch)
			r.env = append(r.env, "FAKE_LAYOUT=index")
			result := r.run()
			if result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			staged := r.inputs + "/nvkectl/nvkectl-linux-" + arch
			contents := hardwareE2EReadFile(t, staged)
			if !strings.Contains(contents, "# arch "+arch+"\n") {
				t.Errorf("the staged nvkectl is not the %s file of the index:\n%s", arch, contents)
			}
			other := "arm64"
			if arch == "arm64" {
				other = "amd64"
			}
			if strings.Contains(contents, "# arch "+other) {
				t.Errorf("the staged nvkectl carries the %s platform's file", other)
			}
			if info, err := os.Stat(staged); err != nil || info.Mode().Perm() != 0o755 {
				t.Errorf("nvkectl mode = %v (%v), want 755", info, err)
			}
			record := hardwareE2EReadStaged(t, r.staged)
			if want := hardwareE2ESHA256([]byte(contents)); record.Files["nvkectl-linux-"+arch] != want {
				t.Errorf("files[nvkectl-linux-%s] = %q, want the digest of the staged file %q", arch, record.Files["nvkectl-linux-"+arch], want)
			}
			_, _, cli := r.refs()
			if got := record.PulledByDigest["cli-"+arch]; got != cli {
				t.Errorf("pulledByDigest[cli-%s] = %q, want the plan's reference %q", arch, got, cli)
			}
			if _, err := os.Lstat(r.inputs + "/nvkectl-pull"); err == nil {
				t.Error("the pull's scratch directory, which holds both platforms' files, was left in the inputs")
			}
		})
	}
}

func TestHardwareE2EStageInputsPullsByDigestStagesLocalArchivesAndRecordsIt(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			r := hardwareE2ENewStageRun(t, arch)
			result := r.run()
			if result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			controller, capi, cli := r.refs()
			const prefix = "localhost/nvke"
			controllerTag := prefix + "/nvke-controller:" + hardwareE2EStageVersion
			capiTag := prefix + "/cluster-api-provider-provisioned:" + hardwareE2EStageVersion
			pull := r.nvkr + " release pull --reference " + r.release() + " --output " + r.cliOutput() +
				" --out " + r.inputs + "/nvkectl-pull/out --workspace " + r.inputs + "/nvkectl-pull/workspace --timeout 25m --format json --ui plain --no-color"

			calls := r.calls()
			for _, want := range []string{
				"timeout --kill-after=30s 30m docker pull --quiet --platform linux/" + arch + " " + controller,
				"timeout --kill-after=30s 30m docker pull --quiet --platform linux/" + arch + " " + capi,
				"timeout 2m docker tag " + controller + " " + controllerTag,
				"timeout 2m docker tag " + capi + " " + capiTag,
				"timeout --kill-after=30s 15m docker save --platform linux/" + arch + " -o " + r.inputs + "/controller.tar " + controllerTag,
				"timeout --kill-after=30s 15m docker save --platform linux/" + arch + " -o " + r.inputs + "/capi-provisioned.tar " + capiTag,
				"timeout --kill-after=30s 30m docker buildx build --platform linux/" + arch + " --load -t nke-e2e-profiles:local " + r.harness + "/controller/test/fixtures",
				"timeout --kill-after=30s 15m docker save --platform linux/" + arch + " -o " + r.inputs + "/profiles.tar nke-e2e-profiles:local",
				"timeout --kill-after=30s 30m " + pull,
				r.nvkr + " release pull --reference " + r.release() + " --output " + r.cliOutput() + " --out " + r.inputs + "/nvkectl-pull/out --workspace " + r.inputs +
					"/nvkectl-pull/workspace --timeout 25m --format json --ui plain --no-color",
			} {
				hardwareE2ERequireCall(t, calls, want)
			}
			// The fake timeout logs the bound it was given and then runs the command, which logs its own
			// call, so each external call must directly follow the timeout line that wrapped it. Looking
			// for any matching line would let one wrapper vouch for two identical calls.
			external := 0
			for index, call := range calls {
				if !strings.HasPrefix(call, "docker ") && !strings.HasPrefix(call, r.nvkr+" ") {
					continue
				}
				external++
				if index == 0 || !strings.HasPrefix(calls[index-1], "timeout ") || !strings.HasSuffix(calls[index-1], " "+call) {
					t.Errorf("an external call ran outside its own timeout: %q", call)
				}
			}
			if external == 0 {
				t.Error("the fakes recorded no calls")
			}
			for _, ref := range []string{controller, capi} {
				hardwareE2ERequireCall(t, calls, "timeout 2m docker image inspect --format {{json .RepoDigests}} "+ref)
			}

			record := hardwareE2EReadStaged(t, r.staged)
			if record.Schema != "nvkr.dev/hardware-e2e-staged/v1" || record.Arch != arch || record.Target != r.target {
				t.Errorf("record schema/arch/target = %q/%q/%q", record.Schema, record.Arch, record.Target)
			}
			if record.ControllerVersionCheck != "matched" {
				t.Errorf("controllerVersionCheck = %q, want matched", record.ControllerVersionCheck)
			}
			wantCLICheck := "not-determined"
			if hardwareE2EStageCanRunNvkectl(arch) {
				wantCLICheck = "matched"
			}
			if record.CLIVersionCheck != wantCLICheck {
				t.Errorf("cliVersionCheck = %q, want %q: only a binary for the host can be run", record.CLIVersionCheck, wantCLICheck)
			}
			if record.ImagePrefix != prefix {
				t.Errorf("imagePrefix = %q, want %q", record.ImagePrefix, prefix)
			}
			// The synthetic node images come from the plan's release, so only what the lane takes from
			// NVKE is named as not built by NVKR.
			if want := []string{"deploy-path", "imager-efi", "site-profiles"}; !slices.Equal(record.NotNvkrBuilt, want) {
				t.Errorf("notNvkrBuilt = %v, want %v", record.NotNvkrBuilt, want)
			}
			wantPulled := map[string]string{"controller": controller, "capi-provisioned": capi, "cli-" + arch: cli}
			if len(record.PulledByDigest) != len(wantPulled) {
				t.Errorf("pulledByDigest = %v, want %v", record.PulledByDigest, wantPulled)
			}
			for slot, want := range wantPulled {
				if record.PulledByDigest[slot] != want {
					t.Errorf("pulledByDigest[%s] = %q, want %q", slot, record.PulledByDigest[slot], want)
				}
			}

			files := map[string]string{
				"controller.tar":        r.inputs + "/controller.tar",
				"capi-provisioned.tar":  r.inputs + "/capi-provisioned.tar",
				"profiles.tar":          r.inputs + "/profiles.tar",
				"nvkectl-linux-" + arch: r.inputs + "/nvkectl/nvkectl-linux-" + arch,
			}
			if len(record.Files) != len(files) {
				t.Errorf("files = %v, want exactly %d entries", record.Files, len(files))
			}
			for name, filename := range files {
				if want := hardwareE2ESHA256([]byte(hardwareE2EReadFile(t, filename))); record.Files[name] != want {
					t.Errorf("files[%s] = %q, want the digest of %s (%q)", name, record.Files[name], filename, want)
				}
			}
			// The controller archive holds the localhost name, which no registry answers to.
			if got, want := hardwareE2EReadFile(t, files["controller.tar"]), "archive "+controllerTag+"\n"; got != want {
				t.Errorf("controller.tar = %q, want %q", got, want)
			}
			if got, want := hardwareE2EReadFile(t, files["capi-provisioned.tar"]), "archive "+capiTag+"\n"; got != want {
				t.Errorf("capi-provisioned.tar = %q, want %q", got, want)
			}
			// What the pull wrote is staged and the pull's own scratch is gone.
			if _, err := os.Lstat(r.inputs + "/nvkectl-pull"); err == nil {
				t.Error("the pull's scratch directory was left in the inputs")
			}
			if info, err := os.Stat(files["nvkectl-linux-"+arch]); err != nil || info.Mode().Perm() != 0o755 {
				t.Errorf("nvkectl mode = %v (%v), want 755", info, err)
			}

			if got, want := hardwareE2EReadFile(t, r.stepEnv), hardwareE2EStageEnvSeed+"SITE_IMAGES=localhost/nvke\nSITE_NVKE_CONTROLLER_REPOSITORY=nvke-controller\n"; got != want {
				t.Errorf("step env = %q, want %q", got, want)
			}
			for filename, want := range map[string]os.FileMode{r.staged: 0o600, r.inputs: 0o700} {
				if info, err := os.Stat(filename); err != nil || info.Mode().Perm() != want {
					t.Errorf("%s mode = %v (%v), want %o", filename, info, err, want)
				}
			}
		})
	}
}

func TestHardwareE2EStageInputsReportsWhatItCouldNotCheck(t *testing.T) {
	tests := []struct {
		name   string
		label  string
		prefix string
		want   string
	}{
		{name: "label with the leading v", label: hardwareE2EStageVersion, want: "matched"},
		{name: "label without the leading v", label: strings.TrimPrefix(hardwareE2EStageVersion, "v"), want: "matched"},
		{name: "no label says it could not decide", label: "", want: "not-determined"},
		{name: "a chosen localhost prefix", label: hardwareE2EStageVersion, prefix: "localhost/nvkr-hardware-e2e", want: "matched"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := hardwareE2ENewStageRun(t, "amd64")
			r.env = append(r.env, "FAKE_LABEL="+tt.label)
			wantPrefix := "localhost/nvke"
			if tt.prefix != "" {
				r.args = append(r.args, "--image-prefix", tt.prefix)
				wantPrefix = tt.prefix
			}
			result := r.run()
			if result.exit != 0 {
				t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
			}
			record := hardwareE2EReadStaged(t, r.staged)
			if record.ControllerVersionCheck != tt.want {
				t.Errorf("controllerVersionCheck = %q, want %q", record.ControllerVersionCheck, tt.want)
			}
			if !strings.Contains(result.output, "controller version check: "+tt.want) {
				t.Errorf("the script should say what it could check:\n%s", result.output)
			}
			if got, want := hardwareE2EReadFile(t, r.stepEnv), hardwareE2EStageEnvSeed+"SITE_IMAGES="+wantPrefix+"\nSITE_NVKE_CONTROLLER_REPOSITORY=nvke-controller\n"; got != want {
				t.Errorf("step env = %q, want %q", got, want)
			}
			controller, _, _ := r.refs()
			hardwareE2ERequireCall(t, r.calls(), "timeout 2m docker tag "+controller+" "+wantPrefix+"/nvke-controller:"+hardwareE2EStageVersion)
		})
	}

	t.Run("without a step environment file nothing is appended", func(t *testing.T) {
		r := hardwareE2ENewStageRun(t, "amd64")
		r.args = hardwareE2EDropFlag(r.args, "--step-env", "")
		if result := r.run(); result.exit != 0 {
			t.Fatalf("exit %d, want 0:\n%s", result.exit, result.output)
		}
		if got := hardwareE2EReadFile(t, r.stepEnv); got != hardwareE2EStageEnvSeed {
			t.Errorf("step env = %q, want it untouched", got)
		}
	})
}

// Only a binary for the host can be run, so the version of nvkectl is checked there and, anywhere else,
// the digest the pull reported is the whole check, which the record says by not-determined.
func TestHardwareE2EStageInputsRefusesAnNvkectlThatReportsAnotherVersion(t *testing.T) {
	arch := runtime.GOARCH
	if !hardwareE2EStageCanRunNvkectl(arch) || (arch != "amd64" && arch != "arm64") {
		t.Skip("only a Linux host of the leg's architecture runs the staged binary")
	}
	for name, reported := range map[string]string{
		"another version": "v9.9.9",
		"the version with a suffix it must not match": hardwareE2EStageVersion + "-rc.1",
		"no version": "",
	} {
		t.Run(name, func(t *testing.T) {
			r := hardwareE2ENewStageRun(t, arch)
			r.env = append(r.env, "FAKE_CLI_VERSION="+reported)
			result := r.run()
			hardwareE2EExpectFailure(t, result, 22, "NVKR-E-VERIFY-FAILED", "asked for nvkectl "+hardwareE2EStageVersion)
			if _, err := os.Lstat(r.inputs); err == nil {
				t.Error("a refusal left the inputs directory")
			}
		})
	}
}

type hardwareE2EStageRefusal struct {
	name    string
	skip    []string
	prepare func(t *testing.T, r *hardwareE2EStageRun)
	exit    int
	code    string
	message string
	// touched is true for a refusal the script can only reach after it started external work.
	touched bool
}

const hardwareE2EStageDigestF = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"

func hardwareE2EStageSetArgs(edit func(args []string) []string) func(*testing.T, *hardwareE2EStageRun) {
	return func(t *testing.T, r *hardwareE2EStageRun) { t.Helper(); r.args = edit(r.args) }
}

func hardwareE2EStageEnv(entries ...string) func(*testing.T, *hardwareE2EStageRun) {
	return func(t *testing.T, r *hardwareE2EStageRun) { t.Helper(); r.env = append(r.env, entries...) }
}

func hardwareE2EStageRefusals() []hardwareE2EStageRefusal {
	usage := func(name, message string, prepare func(*testing.T, *hardwareE2EStageRun)) hardwareE2EStageRefusal {
		return hardwareE2EStageRefusal{name: name, prepare: prepare, exit: 2, code: "NVKR-E-USAGE", message: message}
	}
	unsupported := func(name, message string, prepare func(*testing.T, *hardwareE2EStageRun)) hardwareE2EStageRefusal {
		return hardwareE2EStageRefusal{name: name, prepare: prepare, exit: 13, code: "NVKR-E-UNSUPPORTED", message: message}
	}
	unpinned := func(name, slot, ref string) hardwareE2EStageRefusal {
		return hardwareE2EStageRefusal{
			name: name, prepare: hardwareE2EStageEditComponent(slot, func(c map[string]any) { c["reference"] = ref }),
			exit: 49, code: "NVKR-E-UNPINNED-INPUT", message: slot + " is not a reference pinned by digest",
		}
	}
	engine := func(name, tool string, skip ...string) hardwareE2EStageRefusal {
		return hardwareE2EStageRefusal{name: name, skip: skip, exit: 29, code: "NVKR-E-ENGINE-CAPABILITY", message: "missing " + tool}
	}
	runtime := func(name string, exit int, code, message string, prepare func(*testing.T, *hardwareE2EStageRun)) hardwareE2EStageRefusal {
		return hardwareE2EStageRefusal{name: name, prepare: prepare, exit: exit, code: code, message: message, touched: true}
	}
	fail := func(verb, match string) func(*testing.T, *hardwareE2EStageRun) {
		return hardwareE2EStageEnv("FAKE_FAIL_VERB="+verb, "FAKE_FAIL_MATCH="+match)
	}
	override := func(token, match, value string) func(*testing.T, *hardwareE2EStageRun) {
		return hardwareE2EStageEnv("FAKE_OVERRIDE=" + token + "|" + match + "|" + value)
	}
	otherDigest := func(repo string) string {
		return `["registry.example.test/team/` + repo + `@sha256:` + hardwareE2EStageDigestF + `"]`
	}
	result := func(filter string) func(*testing.T, *hardwareE2EStageRun) {
		return hardwareE2EStageEnv("FAKE_RESULT_EDIT=" + filter)
	}
	const notReported = "did not report the linux/amd64 executable"

	refusals := []hardwareE2EStageRefusal{
		usage("no arguments", "hardware-e2e-stage-inputs.sh --harness", hardwareE2EStageSetArgs(func([]string) []string { return nil })),
		usage("unknown argument", "unknown argument: --bogus", hardwareE2EStageSetArgs(func(a []string) []string { return append(a, "--bogus", "x") })),
		usage("the removed arch flag", "unknown argument: --arch", hardwareE2EStageSetArgs(func(a []string) []string { return append(a, "--arch", "amd64") })),
		usage("flag without a value", "--harness needs a value", hardwareE2EStageSetArgs(func([]string) []string { return []string{"--harness"} })),
		usage("substitutions missing", "not a regular file", hardwareE2EStageSetArgs(func(a []string) []string {
			return hardwareE2ESetFlag(a, "--substitutions", "/nonexistent/substitutions.json")
		})),
		usage("plan missing", "not a regular file", hardwareE2EStageSetArgs(func(a []string) []string {
			return hardwareE2ESetFlag(a, "--plan", "/nonexistent/plan.json")
		})),
		usage("step environment is not a file", "--step-env is not a file", hardwareE2EStageSetArgs(func(a []string) []string {
			return hardwareE2ESetFlag(a, "--step-env", "/nonexistent/step-env")
		})),
		usage("substitutions is a link", "not a regular file", func(t *testing.T, r *hardwareE2EStageRun) {
			link := filepath.Join(r.scratch, "linked.json")
			if err := os.Symlink(r.subs, link); err != nil {
				t.Fatal(err)
			}
			r.args = hardwareE2ESetFlag(r.args, "--substitutions", link)
		}),
		usage("plan is a link", "not a regular file", func(t *testing.T, r *hardwareE2EStageRun) {
			link := filepath.Join(r.scratch, "linked-plan.json")
			if err := os.Symlink(r.plan, link); err != nil {
				t.Fatal(err)
			}
			r.args = hardwareE2ESetFlag(r.args, "--plan", link)
		}),
		usage("harness without the profiles fixture", "is not an NVKE checkout", func(t *testing.T, r *hardwareE2EStageRun) {
			if err := os.Remove(filepath.Join(r.harness, "controller", "test", "fixtures")); err != nil {
				t.Fatal(err)
			}
		}),
		usage("harness is a link", "is not an NVKE checkout", func(t *testing.T, r *hardwareE2EStageRun) {
			link := filepath.Join(r.scratch, "linked-nvke")
			if err := os.Symlink(r.harness, link); err != nil {
				t.Fatal(err)
			}
			r.args = hardwareE2ESetFlag(r.args, "--harness", link)
		}),
		usage("nvkr that is not executable", "--nvkr is not an executable regular file", func(t *testing.T, r *hardwareE2EStageRun) {
			if err := os.Chmod(r.nvkr, 0o600); err != nil {
				t.Fatal(err)
			}
		}),
		usage("nvkr that is a link", "--nvkr is not an executable regular file", func(t *testing.T, r *hardwareE2EStageRun) {
			link := filepath.Join(r.scratch, "linked-nvkr")
			if err := os.Symlink(r.nvkr, link); err != nil {
				t.Fatal(err)
			}
			r.args = hardwareE2ESetFlag(r.args, "--nvkr", link)
		}),

		unsupported("substitution record of another schema", "unsupported schema", func(t *testing.T, r *hardwareE2EStageRun) {
			hardwareE2EEditJSON(t, r.subs, func(record map[string]any) { record["schema"] = "nvkr.dev/hardware-e2e-substitutions/v0" })
		}),
		unsupported("an architecture other than amd64 or arm64", "unsupported architecture: s390x", hardwareE2EStageEditPlan(func(plan map[string]any) {
			hardwareE2EInputs(plan, 0)["capabilities"].(map[string]any)["arch"] = "s390x"
		})),
		unsupported("a prefix a registry could answer to", "must be a localhost/ name", hardwareE2EStageSetArgs(func(a []string) []string {
			return append(a, "--image-prefix", "ghcr.io/example/nvke")
		})),
		unsupported("an uppercase prefix", "must be a localhost/ name", hardwareE2EStageSetArgs(func(a []string) []string {
			return append(a, "--image-prefix", "localhost/Nvke")
		})),
		unsupported("a prefix with a trailing slash", "must be a localhost/ name", hardwareE2EStageSetArgs(func(a []string) []string {
			return append(a, "--image-prefix", "localhost/nvke/")
		})),
		unsupported("a prefix of only localhost", "must be a localhost/ name", hardwareE2EStageSetArgs(func(a []string) []string {
			return append(a, "--image-prefix", "localhost")
		})),

		{
			name: "a plan that is not the one the record names", exit: 22, code: "NVKR-E-VERIFY-FAILED", message: "not the one the substitution record names",
			prepare: func(t *testing.T, r *hardwareE2EStageRun) {
				hardwareE2EEditJSON(t, r.plan, func(plan map[string]any) { plan["trusted"] = true })
			},
		},
		{
			name: "a target the plan does not have", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "no single target e2e/absent",
			prepare: hardwareE2EStageSetArgs(func(a []string) []string { return hardwareE2ESetFlag(a, "--target", "e2e/absent") }),
		},
		{
			name: "a target the plan has twice", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "no single target",
			prepare: hardwareE2EStageEditPlan(func(plan map[string]any) {
				plan["targets"] = append(hardwareE2ETargets(plan), hardwareE2ETargets(plan)[0])
			}),
		},

		unpinned("a tag instead of a digest", "capi-provisioned", "registry.example.test/team/capi:v1"),
		unpinned("an oci scheme", "capi-provisioned", "oci://registry.example.test/team/capi@sha256:"+hardwareE2EDigest("b")),
		unpinned("another scheme", "capi-provisioned", "https://registry.example.test/team/capi@sha256:"+hardwareE2EDigest("b")),
		unpinned("a short digest", "capi-provisioned", "registry.example.test/team/capi@sha256:"+hardwareE2EDigest("b")[:63]),
		unpinned("an uppercase digest", "capi-provisioned", "registry.example.test/team/capi@sha256:"+strings.ToUpper(hardwareE2EDigest("b"))),
		unpinned("a digest on no repository", "capi-provisioned", "registry.example.test@sha256:"+hardwareE2EDigest("b")),
		unpinned("controller not pinned", "controller", "registry.example.test/team/controller:latest"),
		{
			name: "cli not pinned", exit: 49, code: "NVKR-E-UNPINNED-INPUT", message: "cli-amd64 is not a reference pinned by digest",
			prepare: hardwareE2EStageEditComponent("cli-amd64", func(c map[string]any) { c["reference"] = "registry.example.test/team/cli:latest" }),
		},
		{
			name: "a controller in another namespace", exit: 49, code: "NVKR-E-UNPINNED-INPUT", message: "is not a product artifact beside the Release root",
			prepare: hardwareE2EStageEditComponent("controller", func(c map[string]any) {
				c["reference"] = "registry.example.test/other/controller@sha256:" + hardwareE2EDigest("a")
			}),
		},
		{
			name: "a cli that is a metadata root", exit: 49, code: "NVKR-E-UNPINNED-INPUT", message: "is not a product artifact beside the Release root",
			prepare: hardwareE2EStageEditComponent("cli-amd64", func(c map[string]any) {
				c["reference"] = "registry.example.test/team/releases-cli@sha256:" + hardwareE2EDigest("c")
			}),
		},
		{
			name: "a Release root pinned by tag", exit: 49, code: "NVKR-E-UNPINNED-INPUT", message: "the Release publication root is not a reference pinned by digest",
			prepare: hardwareE2EStageEditPlan(func(plan map[string]any) {
				plan["release"] = map[string]any{"reference": "registry.example.test/team/releases:v1"}
			}),
		},
		{
			name: "no Release root", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "names no Release publication root",
			prepare: hardwareE2EStageEditPlan(func(plan map[string]any) { delete(plan, "release") }),
		},
		{
			name: "no capi-provisioned reference", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "carries no capi-provisioned reference",
			prepare: hardwareE2EStageEditComponent("capi-provisioned", func(c map[string]any) { delete(c, "reference") }),
		},
		{
			name: "no controller reference", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "carries no controller reference",
			prepare: hardwareE2EStageEditComponent("controller", func(c map[string]any) { delete(c, "reference") }),
		},
		{
			name: "no cli for this architecture", exit: 41, code: "NVKR-E-RELEASE-INCOMPLETE", message: "carries no cli-amd64 reference",
			prepare: hardwareE2EStageEditComponent("cli-amd64", func(c map[string]any) { delete(c, "reference") }),
		},

		engine("no container engine", "docker", "docker"),
		engine("no timeout", "timeout", "timeout"),
		engine("no jq", "jq", "jq"),
		engine("no digest tool", "sha256sum or shasum", "sha256sum", "shasum"),

		{
			name: "an inputs directory that exists", prepare: func(t *testing.T, r *hardwareE2EStageRun) {
				if err := os.Mkdir(r.inputs, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			exit: 47, code: "NVKR-E-IMMUTABLE-VIOLATION", message: "refusing to replace",
		},
		{
			name: "a staged record that exists", prepare: func(t *testing.T, r *hardwareE2EStageRun) {
				if err := os.WriteFile(r.staged, []byte("earlier\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			exit: 47, code: "NVKR-E-IMMUTABLE-VIOLATION", message: "refusing to replace",
		},

		runtime("controller pull fails", 20, "NVKR-E-FETCH-FAILED", "could not pull controller", fail("pull", "team/controller")),
		runtime("capi-provisioned pull fails", 20, "NVKR-E-FETCH-FAILED", "could not pull capi-provisioned", fail("pull", "team/capi")),
		runtime("digest inspection fails", 22, "NVKR-E-VERIFY-FAILED", "could not inspect controller", fail("inspect", "RepoDigests")),
		runtime("controller reports another digest", 22, "NVKR-E-VERIFY-FAILED", "does not include the pinned",
			override("RepoDigests", "team/controller", otherDigest("controller"))),
		runtime("capi-provisioned reports another digest", 22, "NVKR-E-VERIFY-FAILED", "capi-provisioned was pulled as",
			override("RepoDigests", "team/capi", otherDigest("capi"))),
		runtime("digests are null", 22, "NVKR-E-VERIFY-FAILED", "does not include the pinned", override("RepoDigests", "team/controller", "null")),
		runtime("digests are empty", 22, "NVKR-E-VERIFY-FAILED", "does not include the pinned", override("RepoDigests", "team/controller", "[]")),
		runtime("platform inspection fails", 22, "NVKR-E-VERIFY-FAILED", "could not inspect the platform", fail("inspect", "Architecture")),
		runtime("controller is another architecture", 22, "NVKR-E-VERIFY-FAILED", "controller is linux/s390x, not linux/amd64",
			override("Architecture", "team/controller", "linux/s390x")),
		runtime("capi-provisioned is another architecture", 22, "NVKR-E-VERIFY-FAILED", "capi-provisioned is linux/s390x, not linux/amd64",
			override("Architecture", "team/capi", "linux/s390x")),
		runtime("controller is another operating system", 22, "NVKR-E-VERIFY-FAILED", "controller is windows/amd64, not linux/amd64",
			override("Architecture", "team/controller", "windows/amd64")),
		runtime("tag fails", 22, "NVKR-E-VERIFY-FAILED", "could not tag controller", fail("tag", "")),
		runtime("saving the controller fails", 20, "NVKR-E-FETCH-FAILED", "could not save", fail("save", "nvke-controller")),
		runtime("saving the controller writes nothing", 22, "NVKR-E-VERIFY-FAILED", "wrote nothing", hardwareE2EStageEnv("FAKE_SAVE_EMPTY_MATCH=nvke-controller")),
		runtime("saving capi-provisioned writes nothing", 22, "NVKR-E-VERIFY-FAILED", "wrote nothing", hardwareE2EStageEnv("FAKE_SAVE_EMPTY_MATCH=cluster-api-provider-provisioned")),
		runtime("the controller image reports another version", 22, "NVKR-E-VERIFY-FAILED", "the controller image reports version v0.99.0, but the plan names "+hardwareE2EStageVersion,
			hardwareE2EStageEnv("FAKE_LABEL=v0.99.0")),
		runtime("the controller labels cannot be read", 22, "NVKR-E-VERIFY-FAILED", "could not read the controller image labels", fail("inspect", "Labels")),
		runtime("the profiles build fails", 21, "NVKR-E-BUILD-FAILED", "could not build the site profiles fixture", fail("buildx", "")),
		runtime("saving the profiles fails", 20, "NVKR-E-FETCH-FAILED", "could not save the site profiles image", fail("save", "nke-e2e-profiles")),
		runtime("saving the profiles writes nothing", 22, "NVKR-E-VERIFY-FAILED", "saving the site profiles image wrote nothing", hardwareE2EStageEnv("FAKE_SAVE_EMPTY_MATCH=nke-e2e-profiles")),

		runtime("the nvkectl pull fails", 20, "NVKR-E-FETCH-FAILED", "could not pull cli from", hardwareE2EStageEnv("FAKE_NVKR=fail")),
		runtime("the nvkectl pull leaves no binary", 22, "NVKR-E-VERIFY-FAILED", "left no regular file", hardwareE2EStageEnv("FAKE_NVKR=nofile")),
		runtime("the nvkectl pull leaves a link", 22, "NVKR-E-VERIFY-FAILED", "left no regular file", hardwareE2EStageEnv("FAKE_NVKR=symlink")),
		runtime("the pull reports another schema", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.schemaVersion = "nvkr.dev/release-pull-result/v2"`)),
		runtime("the pull reports another reference", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.reference = "registry.example.test/team/releases@sha256:`+hardwareE2EStageDigestF+`"`)),
		runtime("the pull reports another destination", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.destination = "/elsewhere"`)),
		runtime("the pull reports another output", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.output.name = "controller"`)),
		runtime("the pull reports a different kind", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.output.kind = "image"`)),
		runtime("the pull reports another operating system", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.output.os = "darwin"`)),
		runtime("the pull reports another architecture", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.output.arch = "arm64"`)),
		runtime("the pull reports another digest", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.output.digest = "sha256:`+hardwareE2EStageDigestF+`"`)),
		runtime("the pull reports another payload", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.payload = "image"`)),
		runtime("the pull reports two files", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.files += .files`)),
		runtime("the pull reports no files", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.files = []`)),
		runtime("the pull reports another file name", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.files[0].path = "nvkectl-linux-amd64"`)),
		runtime("the pull reports a digest that is not typed", 22, "NVKR-E-VERIFY-FAILED", notReported, result(`.files[0].sha256 = "abc"`)),
		runtime("the pull reports a digest the file does not have", 22, "NVKR-E-VERIFY-FAILED", "does not hash to the sha256 the pull reported", result(`.files[0].sha256 = "sha256:`+hardwareE2EStageDigestF+`"`)),
	}
	// The same pull when nvkectl is an executable index, as the current Release publishes it: no platform of its
	// own, one file for each required platform, and the leg takes the one of its own architecture. The leg here is
	// amd64, whose file is the first of the two.
	asIndex := func(filter string) func(*testing.T, *hardwareE2EStageRun) {
		return hardwareE2EStageEnv("FAKE_LAYOUT=index", "FAKE_RESULT_EDIT="+filter)
	}
	indexPull := func(mode string) func(*testing.T, *hardwareE2EStageRun) {
		return hardwareE2EStageEnv("FAKE_LAYOUT=index", "FAKE_NVKR="+mode)
	}
	refusals = append(refusals,
		runtime("an index that does not require the leg's platform", 22, "NVKR-E-VERIFY-FAILED", notReported,
			asIndex(`.output.executableIndex.requiredPlatforms = ["linux/arm64"]`)),
		runtime("an index with no file for the leg's platform", 22, "NVKR-E-VERIFY-FAILED", notReported,
			asIndex(`.files = [.files[] | select(.path | startswith("linux-arm64/"))]`)),
		runtime("an index with two files for the leg's platform", 22, "NVKR-E-VERIFY-FAILED", notReported,
			asIndex(`.files = [.files[0], .files[0]]`)),
		runtime("an index file path that climbs out of its platform directory", 22, "NVKR-E-VERIFY-FAILED", notReported,
			asIndex(`.files[0].path = "linux-amd64/../../evil"`)),
		runtime("an index file path in another layout", 22, "NVKR-E-VERIFY-FAILED", notReported,
			asIndex(`.files[0].path = "amd64/nvkectl"`)),
		runtime("an index that also claims a platform of its own", 22, "NVKR-E-VERIFY-FAILED", notReported,
			asIndex(`.output.os = "linux"`)),
		runtime("an index with another digest", 22, "NVKR-E-VERIFY-FAILED", notReported,
			asIndex(`.output.digest = "sha256:`+hardwareE2EStageDigestF+`"`)),
		runtime("an index file digest that is not typed", 22, "NVKR-E-VERIFY-FAILED", notReported,
			asIndex(`.files[0].sha256 = "abc"`)),
		runtime("an index file digest the file does not have", 22, "NVKR-E-VERIFY-FAILED", "does not hash to the sha256 the pull reported",
			asIndex(`.files[0].sha256 = "sha256:`+hardwareE2EStageDigestF+`"`)),
		runtime("an index pull that leaves no file for the leg", 22, "NVKR-E-VERIFY-FAILED", "left no regular file", indexPull("nofile")),
		runtime("an index pull that leaves a link for the leg", 22, "NVKR-E-VERIFY-FAILED", "left no regular file", indexPull("symlink")),
	)
	for _, flag := range []string{"--harness", "--plan", "--target", "--substitutions", "--nvkr", "--inputs", "--staged"} {
		refusals = append(refusals, usage("missing "+flag, "hardware-e2e-stage-inputs.sh --harness", hardwareE2EStageSetArgs(func(a []string) []string {
			return hardwareE2EDropFlag(a, flag, "")
		})))
	}
	for _, slot := range []string{"controller", "capi-provisioned", "cli-amd64"} {
		for _, version := range []string{"0.24.0", "latest", "v1.2", "v1.2.3-", "v1.2.3+build"} {
			refusals = append(refusals, unsupported(slot+" version "+version, "not a release version: "+version,
				hardwareE2EStageEditComponent(slot, func(c map[string]any) { c["version"] = version })))
		}
	}
	return refusals
}

func TestHardwareE2EStageInputsRefusesWhatItCannotStageAndLeavesNothingBehind(t *testing.T) {
	for _, tt := range hardwareE2EStageRefusals() {
		t.Run(tt.name, func(t *testing.T) {
			r := hardwareE2ENewStageRun(t, "amd64", tt.skip...)
			if tt.prepare != nil {
				tt.prepare(t, r)
			}
			// What existed before the run is what must exist after a refusal.
			_, inputsExisted := os.Lstat(r.inputs)
			stagedBefore, stagedErr := os.ReadFile(r.staged)

			result := r.run()
			hardwareE2EExpectFailure(t, result, tt.exit, tt.code, tt.message)

			if _, err := os.Lstat(r.inputs); (err == nil) != (inputsExisted == nil) {
				t.Errorf("inputs directory existence changed across the refusal (before %v, after %v)", inputsExisted, err)
			}
			if stagedErr == nil {
				if got := hardwareE2EReadFile(t, r.staged); got != string(stagedBefore) {
					t.Errorf("a refusal rewrote the staged record: %q", got)
				}
			} else if _, err := os.Lstat(r.staged); err == nil {
				t.Error("a refusal left a staged record")
			}
			if got := hardwareE2EReadFile(t, r.stepEnv); got != hardwareE2EStageEnvSeed {
				t.Errorf("a refusal wrote to the step environment: %q", got)
			}
			if calls := r.calls(); !tt.touched && len(calls) > 0 {
				t.Errorf("a refusal that needs no external work still made calls:\n%s", strings.Join(calls, "\n"))
			}
		})
	}
}

func TestHardwareE2EStageInputsKeepsAnExistingInputsDirectoryItRefusedToReplace(t *testing.T) {
	r := hardwareE2ENewStageRun(t, "amd64")
	if err := os.Mkdir(r.inputs, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(r.inputs, "earlier.tar")
	if err := os.WriteFile(sentinel, []byte("earlier\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hardwareE2EExpectFailure(t, r.run(), 47, "NVKR-E-IMMUTABLE-VIOLATION", "refusing to replace")
	if got := hardwareE2EReadFile(t, sentinel); got != "earlier\n" {
		t.Errorf("the refusal changed an existing inputs directory: %q", got)
	}
}
