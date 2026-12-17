# Validation planners

These authored inputs tell `nvkr release validation-plan` how to turn one authenticated release into validation targets.
A plan is descriptive and carries no qualification authority. See the
[operator reference](../../../docs/external-test-output-contract.md#plan-what-to-validate-for-a-release).

| File | Purpose |
|---|---|
| `config.yaml` | The planners to run. Each entry pairs a built-in planner with the executor that runs its targets and the planner's own configuration |
| `nvke-qualify/planner.json` | The subject, scope and suite the `nvke-qualify` planner plans for |
| `nvke-qualify/subject.yaml` | NVKE-schema document: which components and dependencies the end-to-end suite is given |
| `nvke-qualify/policy.yaml` | NVKE-schema document: the streams and the scopes over them |
| `nvke-qualify/registry.yaml` | NVKE-schema document: how each component resolves to a version and a location |

The three `nvke-qualify` documents use NVKE's schema (`apiVersion: nvke.nvidia.com/v1alpha1`, with the kinds
`Qualification`, `QualificationPolicy` and `QualificationRegistry`), because NVKE's planner reads them. Their
kind names are NVKE's. They grant no qualification authority here, and the NVKR qualification policy that
authenticates a release is a separate document.

These files decide which artifacts are used and which configurations are covered, so they are authored and
reviewed like any other input and are never generated at run time. Only run-scoped values arrive with
`--planner-var planner.key=value`.

## The `nvke-qualify` planner

The release supplies the controller, the cluster API provider, the command-line binary for each architecture
and the node image for each architecture. A component's version is the module tag of the source that built its release output, which is the source tag with a monorepo's module prefix removed and the leading `v` kept, such as `v0.23.0` for `cli/v0.23.0`. It is the spelling NVKR stamps into the build, so a suite can compare it with what the component reports. Its
location is that output's digest-pinned reference. An output built from components at different source tags has
no single version, and a component that needs one fails the plan. A node image is built from components at different source tags, so NVKE's
resolution gives it a location and no version. Its version is the module tag of the source that built its operating
system image component, which `registry.yaml` names with `versionComponent` and the planner reads from the
release, so the version is the NVKE tag and the plan fails when that component has no tagged source.

Its location is assumed on the artifact CDN, as NVKE assumes its own images. `registry.yaml` names the CDN as a
source and the entry adds a `path`, and the planner builds
`<artifact-cdn>/<path>/blobs/sha256/<raw payload digest>`, which is the key object-store publication gives a payload,
so the path must match the destination's serving prefix. Nothing checks that an object is there. The plan
also carries the output's digest-pinned registry reference and its raw payload digest from the release's signed metadata,
and `payloadDigest` is what authenticates the bytes a job fetches, so the URL is only where to look. A run can name
the https URL a copy is served at instead with `--planner-var nvke-qualify.overrides=os-image-<arch>=<url>`. The `overrides` variable takes
the form of NVKE's `qualify plan --overrides`, comma-separated `name=value` pairs, so a value cannot contain a
comma. The planner takes `overrides` and rejects any other variable.

`cli-amd64` and `cli-arm64` both resolve to the `nvkectl` executable index. Each location rule declares
`with.platform` as `linux/amd64` or `linux/arm64`; the planner checks that the authenticated release
metadata contains that platform before returning the index reference. It rejects an older AMD64-only
`nvkectl` output for an ARM64 request. The executor must select the requested OCI child when fetching
the index. Historical releases with separate native outputs need their original registry mapping.

Each target also carries a `testOrigin`, the repository, commit and tree hash its tests are checked out from. It is
the source that built one of the target's components, as the SBOMs the release's signed root binds to its output record it, and never a
branch or a path a person typed. `planner.json` names the component with `testOrigin: {fromInput: <component>}`,
where the component is a key in the target's `components`, and the default is `controller`. A stream can take its
tests from another component with `streams: {<stream name>: {testOrigin: {fromInput: <component>}}}`, and a stream
name the plan does not contain fails the plan. The component must come from one release output that was built from
one source at one commit. A repository recorded with and without a trailing `.git` is one repository. A component that is declared or resolved, an output built from several sources such as
a node image, and an output whose source the SBOMs do not record all fail the plan.

`kube`, `cni-ovn`, `kind`, `clusterctl` and `nerdctl` are resolved by NVKE's own strategies against NVKE's source at the
commit the release was built from. The planner fetches that source itself, so a run needs no NVKE checkout. It takes
the repository, commit and tree hash from the SBOMs the release's signed root binds to its output, for the component `planner.json` names with
`sourceTree: {fromInput: <component>}` (the default is `controller`), imports that one commit into a private directory,
verifies its tree hash and deletes the directory when planning ends. `kind`, `clusterctl` and `nerdctl` are read from
`make/tool-versions.mk` there. `kube` and `cni-ovn` are read from the lock files under `os-image/packages` at the
commit, through the `os-image` component, whose version is the module tag of the source that built the node image and
whose ref is that commit. The node image's lock files are what it carries, so they are read at the commit the node image
was built from, and NVKE reads them at its `os-image` tag, which is the same commit when the tag points there. The
component named by `sourceTree` and the node images are often built at different commits, because a node image is built
from components at their own commits. The two must be one repository. When the node images' commit is not the tree's, it
is fetched into the same private directory beside the tree's commit and its tree hash is verified, so the locks are read
at it while `kind`, `clusterctl` and `nerdctl` stay those of the tree's own commit. The node images must all be built at
one commit. Node images from another repository than the tree, or at different commits from each other, are refused as
ambiguous before anything is fetched, because the lock files are read from one tree. This configuration
is separate from `testOrigin`, although both read the release's recorded sources.

Fetching needs `git`, network access and a repository readable with the credential configuration NVKR's ordinary
developer source policy gives the fetch. The plan always reads the source the release was built from, and a release that
lists no sources is refused.

```sh
nvkr release validation-plan \
  --reference <repository>@sha256:<digest> --qualification-policy inputs/policies/nvke-composite-qualification.yaml \
  --planners inputs/testing/planners
```
