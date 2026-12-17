# ADR-10 — Pluggable builder types (OCI-hermetic · Nix · VM image · prebuilt)

- **Decision status:** Accepted (2026-11-14)
- **Implementation maturity:** Implementation and test evidence do not
  constitute governance ratification.
- **Acceptance-test maturity:** Green unit tests alone do not
  establish end-to-end conformance.
- **Deciders:** njhensley
- **Index:** ADR-10 in the consolidated NVKR ADR set.
- **Relates to:** ADR-07 (reproduction identity & builder profile), ADR-08 (bake-off gate).

- **Scope:** The numbered builder contract is for qualified execution; the later Decision sections define v1
  source lanes and disk compilation. Unencrypted direct-Packer execution is admitted locally and through
  ADR-18's explicit native ARC pipeline-attested route. Qualified Nix/VM execution, general hosted VM
  adapters and general fused large-output wrapped jobs remain capability-gated. Direct-Packer LUKS2 with the
  explicit public bootstrap value below is admitted for raw diagnostics and native ARC publication with
  effective `guest-inventory-v1` or `build-provenance-v1` evidence. The BuildKit lane retains its separate
  contract; ADR-13 owns both current disk-evidence modes and retires strict out-of-band inspection.

## Context

NVKR builds a Kubernetes substrate from pinned upstream inputs and preserves the evidence appropriate to each
producer. Qualified components may be reproduced exactly; wrapped aggregate artifacts remain pipeline-attested
until their own qualified subjects reproduce. NVKR will use **Nix** both to provide repeatable build environments
and to build certain components (notably Kubernetes upstream), so the architecture must **orchestrate more than
one builder**.

The SRD is **neutral on build substrate**. It imposes two relevant constraints: the core must be releasable under
**Apache-2.0** with no *incompatible dependency linked into* it, and only a **qualified** substrate falls inside
the supported/reproducibility boundary (alternatives may be qualified in a later release). No SRD requirement
rejects a particular build system. A single hermetic-OCI build lane was an early *design choice*; this ADR
supersedes it with a builder abstraction and defines Nix as a proposed builder type. Both SRD constraints
hold, and the trust/verify model is untouched.

## Decision

Adopt a **builder abstraction**: one intermediate representation (IR), many builder types — the build-execution
analogue of "one IR, many CI adapters." Nix is **orchestrated as a subprocess** inside a pinned container, never
linked into the core, exactly as other external tools are treated. That satisfies the Apache-2.0 linkage
constraint, and Nix can enter the reproducibility boundary only after its execution and observation adapters pass acceptance.

Local executable diagnostics may cross-compile CGO-free Darwin ARM64 host packages and tarballs in an
explicitly recorded Linux ARM64 OCI toolchain. Payload and toolchain platforms remain separate identity
fields (ADR-12). This does not admit Darwin images, disks, hosted execution, signing or qualified authority.

The explicit `native-go` local diagnostic builder instead uses an already installed host Go SDK and C
compiler. Preparation records the complete SDK tree and compiler byte digests in a canonical, typed
toolchain manifest. Its Environment locators are descriptions; local admission independently remeasures
the installed bytes before workspace creation, and execution checks them before and after compilation.
Vendoring retains its independently pinned Linux OCI image and authenticated source receipt. Compilation
uses a private source copy, private caches, no inherited credentials, and disabled Go dependency downloads.
It declares host networking rather than claiming an enforced network sandbox. System libraries and the
Apple SDK remain host dependencies. This route is unqualified, local only, and rejects signing/publication;
it does not provide hostile-same-UID protection or sealed-descriptor execution. It downloads no compiler.
An output-scoped catalog overlay binds the measured toolchain without changing source pins or source bytes.

1. **Taxonomy (two axes).** An acquisition **lane** — `from-source` XOR `prebuilt` XOR `exclusion` — remains the
   top-level discriminator. A **builder type** refines *from-source only*:
   `builderType ∈ {oci-hermetic, nix, buildkit-rootless, vm-image, native-go}`; `native-go` is restricted to
   the local diagnostic contract above and cannot enter qualified execution.
   The `prebuilt` lane is restricted to byte-preserving fetch plus digest verification. Repackaging,
   normalization, conversion, patching, or any other byte transformation is a build node with a builder type,
   pinned transformation inputs, and profile-bound output (ADR-07); it cannot be hidden inside `prebuilt`
   acquisition. Exclusions remain catalog declarations but cannot be selected as artifact producers; an ordinary
   output requires a nonempty producer set.

2. **What "nix" means.** A `nix` component's artifact is produced from a **locked flake** (`flakeRef` + a fully
   pinned lock over all transitive inputs + an output attribute). "Nix as an *environment* provider" is **not** a
   separate builder; it is a flake-pinned toolchain source feeding an otherwise `oci-hermetic` build. The
   builder-type set stays small and closed.

3. **Granularity: per-component.** Each component declares its builder type. A build may mix `nix`-built and
   `oci-hermetic`-built components, which is safe because verification is builder-agnostic (§5).

4. **Identity.** The builder type and its pins — the container-image digest and flake lock for `nix`, the
   toolchain digest for `oci-hermetic` — are **build-semantic inputs**, part of the IR and therefore of
   `buildDigest`. Switching a selected component's builder changes its generated graph's **Build Digest**;
   no authored build object or variant classifier is involved. For a lowered `vm-image`,
   its selected producer form, exact source-owned entrypoint, declared variable and material bindings, pinned
   toolchain closure, and output contract are likewise build-semantic inputs.

5. **Verification is builder-agnostic and subject-scoped.** Verify recomputes and compares the exact **artifact
   digests** covered by the requested claim and is indifferent to how each artifact was produced. A dependency's
   reproduced digest cannot satisfy its consumer's subject. The trust, attestation, and verification model is
   therefore unchanged; a builder type is only a new way to *populate* a build step.

6. **Uniform invocation.** All builders are invoked through the **same lowering path**, so the local runner and
   every CI backend emit an identical, byte-comparable invocation. `nix` runs inside a **pinned, digest-addressed
   container image**, and its output is extracted from the Nix store result. Artifact packaging and output
   selection remain an orthogonal axis and are not overloaded to carry builder type.

7. **Hermeticity.** A `nix` build's locked input closure is **pre-realized in a network fetch step**, after which
   the build runs **offline**: no network, sandbox on, no external substituters. This mirrors the existing
   fetch-then-offline-build discipline and preserves the no-network-during-compile invariant and the air-gap
   story.

8. **Build isolation (mechanism deferred to a spike).** Nix's build sandbox is in tension with NVKR's deliberately
   least-privileged build isolation. The **target is rootless / user-namespace Nix** in the pinned container:
   sandbox without full privilege escalation. The exact privilege set is a **de-risking spike**, and the resulting
   privilege profile becomes an **output-affecting builder-profile field** (ADR-07). Fallback: single-user Nix
   with the kernel sandbox off, backstopped by the two-machine bake-off.

9. **Reproducibility: verify, don't trust.** Nix raises the probability of bit-identical output — the reason it
   fits hard-to-reproduce upstreams like Kubernetes — but does not guarantee it for every derivation. NVKR's
   guarantee stays **verification-based**: the same verify re-hash **and** the two-machine bake-off apply to `nix`
   components, and the builder profile pins the Nix version and sandbox configuration as output-affecting
   (fail-closed preflight when a `nix` component is present).

10. **Catalog adoption.** Acceptance requires demonstrating `nix` on at least one real component; that capability is not yet implemented. Which components a given catalog builds with Nix is a **catalog-content** decision, not part of
    this ADR.

### Source lanes for v1 production

Each component has exactly one declared production source lane, separate from the qualified builder taxonomy:

| Lane | Contract |
|---|---|
| `hermetic-build` | Pinned source commit/tree and toolchain container; enforced build network denial |
| `wrapped-build` | Pinned external entrypoint at a pinned commit, inside a pinned container with declared network and privilege |
| `acquired` | Digest-pinned upstream bytes; no build claim |

The lane must agree in provenance, Release membership, evidence records, and milestone scope. Unknown or
indeterminate lanes are definition errors. The `buildkit-rootless` builder implements the wrapped-build lane
for OCI-export archives on the admitted Docker or Podman runtime, locally and in generated lifecycle Runs. The direct-Packer VM route has the separate contract below. Other wrapped adapters and Nix
qualified execution remain deferred. A component may select its own digest-pinned toolchain image while
retaining the same pinned source as other components; this changes its build identity, not its source pin.

### Raw Debian output

A Debian package is an output of the existing `host-package` source producer, not a new builder or runtime.
The component declares its platform, pinned toolchain, command, private output directory and archive path
through ordinary catalog fields. Distribution-specific commands and toolchains belong to explicit components;
there is no separate target-profile resolver or inferred distribution/platform default.

A standalone `debian-package` Definition output selects one archive producer. The normal producer session
executes it; existing producer-result authentication, bounded held files and lifecycle staging preserve exact
bytes and rollback on failure. OS consumers use the ordinary material handoff. The archive retains its raw
producer/result subject through ordinary hosted execution,
SBOM inspection, signing and publication. Packaging wraps the unchanged bytes in a standard one-layer OCI
carrier; the wrapper descriptor never replaces the raw subject. Selected package readers and scanners must
bind the exact package, platform and pinned tools through the existing evidence owner. Independent
architecture/ABI acceptance, installation and full-content qualification remain separate.

### Disk-image authoring contract

`disk-image` is an output semantic, independent of how its bytes are obtained. Every such component declares
`disk: {format: qcow2, encryption: none|luks2}`. `vm-image` is one generic from-source builder class for that
output; it is not implied by `disk-image`, so another admitted builder or a future digest-pinned acquisition lane
can produce the same output type. The first schema admits only the from-source form; acquired disks remain
unsupported. Conversely, `vm-image` is valid only for a from-source disk component.

A disk Definition output selects the disk root and every component in its transitive material closure. Catalog
resolution identifies the one root from `outputType: disk-image`; no second root field or implicit catalog
selection exists. A missing or second root, a missing transitive material, and any unrelated selected component
fail admission.

A `vm-image` component selects exactly one producer form. The existing `buildCommand` field represents the
command form; the presence of a `packer` object represents the direct-Packer form. A producer form is an
invocation mechanism, not a builder type or an output semantic:

- `command` records one exact source-owned argument vector. The executable may be `make`, a repository script,
  or another pinned entrypoint. The current argument contract has only the existing `{{.Arch}}` substitution; it
  has no material-manifest placeholder, fixed path, positional argument, or environment-variable handoff. NVKR
  does not infer one or interpret the Makefile or script. Material-bearing command producers therefore remain
  authoring-only until this ADR and the catalog add an explicit typed handoff before lowering is admitted.
- `packer` invokes a pinned Packer executable against a source-owned HCL project and one exact Packer build name.
  NVKR does not generate, rewrite, or interpret HCL. Packer plugins and the VM toolchain are authenticated parts
  of the pre-realized toolchain closure, not downloads discovered during image construction. The Packer
  executable and every host executable that Packer or a plugin resolves through `PATH` are exact-digest inputs;
  admitted execution constructs `PATH` only from that held closure and never exposes the ambient host path.
  The Linux held-executable boundary admits only ELF files. Scripts and other binfmt-dispatched formats fail
  capability admission because holding their bytes does not authenticate the selected host interpreter. The
  outer realized-runtime adapter must additionally authenticate the ELF dynamic loader and shared-library
  closure; a future script lane must bind its interpreter in that same closure.
  The separate local Mac diagnostic uses native Mach-O snapshots. Apple's system utilities execute at their
  exact protected regular-file paths under `/bin` or `/usr/bin`, with root ownership, non-writable parent
  checks and matching bundle digests before and after execution. Private `PATH` aliases retain their declared
  command names, including `tar` resolving to `bsdtar`. This changes no system signature or security policy.
  Native firmware data belongs to the selected binary bundle. Stable `/nvkr/toolchain/` file references
  resolve only through that bundle's captured private file closure; physical paths never replace them in
  the logical graph. Installed dynamic libraries and system interpreters remain host dependencies of this
  unqualified lane; these checks do not provide Linux's sealed-executable guarantee or qualified runtime closure.

The direct-Packer authoring form names the stable boundary that compilation records and future execution must
enforce. The concrete projection values below match the source-owned
[NVKE direct-Packer contract](https://github.com/dsx-ai-factory/nvke/blob/726f76944404e1106626b8333d3576bdf67b575b/os-image/packer/variables.pkr.hcl#L14-L58);
they are example producer vocabulary, not NVKR-reserved values.

```yaml
builderType: vm-image
buildNetwork: default
packer:
  projectPath: os-image/packer
  packerVersion: 1.15.4
  buildName: nke-node-non-fde.qemu.nke-non-fde
  architectureVariable: architecture
  acceleratorVariable: accelerator
  materialManifestVariable: material_manifest
  materialManifest: # optional producer-owned wire projection
    schemaVersion: nke.dev/os-image-materials/v1
    kinds:
      image-inputs: archive
      installer-iso: disk-image
  outputDirectoryVariable: output_directory
  sshPrivateKeyVariable: ssh_private_key_file # optional as a pair
  sshPublicKeyVariable: ssh_public_key_file   # optional as a pair
  buildLogDirectoryVariable: build_log_directory # optional source contract
  httpDirectoryVariable: http_directory           # optional source contract
  variables:
    image_variant: standard
materials:
  image-inputs: nvke-image-inputs
  installer-iso: ubuntu-installer-iso
artifactPath: nvke-node.qcow2
```

`projectPath` is relative to the pinned source root. `buildName` is the exact compiled build name execution
passes as one `-only=<buildName>` argument; Packer documents names such as
`my_build.amazon-ebs.first-example`. NVKR rejects Packer's list and glob selection syntax because one component
produces one declared artifact. Catalog loading checks bounded UTF-8 argument transport that rejects control,
format, line/paragraph-separator and non-ASCII space-separator characters, distinct bindings, and exact
`buildName` selection without list or glob syntax. It does not parse HCL or claim
that the named build or variables exist. Before any image construction or output collection, admitted lowering
must invoke the pinned Packer executable's `validate` command against the pinned project, the exact build name,
and the declared variable bindings, and fail closed on any diagnostic, including a warning returned with exit
status zero when `-only` matches no build. For a named HCL build block, the selector is the complete compiled
name (for example `nke-node-non-fde.qemu.nke-non-fde`), not only the source type and source name. `artifactPath` is relative to the private
output directory bound through `outputDirectoryVariable`. `architectureVariable` always carries the selected
target architecture. `acceleratorVariable` always carries the admitted `kvm` or `tcg` route; a source-owned
default cannot override that decision. The required variable names and any source-exposed log or HTTP directory
mapping are explicit and distinct, so NVKR never guesses HCL names. Cache, temporary, configuration and home
directories remain runtime-owned standard paths rather than authored HCL-variable mappings.
The optional SSH private/public variable-name pair, when declared, receives paths to an attempt-local keypair
created inside the private execution root. That handoff remains reserved and unrealized until the authenticated
OCI executor supplies the attempt-local keypair. The variable names affect Build identity; generated key bytes and
paths affect only the Run and never enter the catalog, logical Build identity, logs or evidence.
`packerVersion` is an exact logical input. The admitted runtime compares it with the Packer executable inside the
digest-pinned OCI toolchain before validation. The source-owned HCL constrains required plugins; the same OCI
digest authenticates their preinstalled bytes, and execution exposes only its fixed read-only plugin directory.
`packer.variables` contains only public literal strings. It is not a
credential channel, and future invocation records expose these values. The pinned Packer subprocess remains
authoritative for checking their names and values against source-owned HCL declarations.

Packer v1.15.4's
[`validate` implementation](https://github.com/hashicorp/packer/blob/v1.15.4/command/validate.go) emits the clean
success line only after diagnostic handling returns zero, and its
[`validate` tests](https://github.com/hashicorp/packer/blob/v1.15.4/command/validate_test.go) fix clean stdout to
exactly `The configuration is valid.` plus a newline while demonstrating that warnings can precede that line on
stdout with exit status zero. The connected local OCI driver therefore accepts only that clean line (ignoring
surrounding whitespace) with empty stderr; any other output fails closed. Driver admission and lifecycle are
contract-tested. Before the first external runtime command, the driver uses a lifecycle-issued opaque capability
for the immutable attempt directory to retain and recheck the exact material-manifest bytes. When the source
contract declares `buildLogDirectoryVariable`, the driver also copies only regular files from that source-owned
directory after the build returns and before private containers, volumes and workspace state are reaped. Entry,
file and aggregate byte counts are bounded. Missing, timed-out or oversized log collection records an incomplete
diagnostic marker without discarding a separately verified successful disk. Absolute or traversing paths, links, devices, duplicate paths and
replacement of an existing diagnostic set fail closed. These files are non-authoritative diagnostics, not Build,
Artifact or qualification evidence. The supported route supplies no secret channel. Its FDE exception accepts
only the explicitly public bootstrap value below; other encrypted inputs fail before work.
the adapter does not retain the generated SSH key, environment, home, configuration, cache, HTTP or output
directories. The [2026-10-01 ARC evidence](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-01-nke-arc-os-builds.md) records committed-code
Docker/Packer/NVKE ARM64 and AMD64 execution and boot smoke at the recorded source pin. These use the local
adapter on ARC, separate from generated hosted execution. The later
[NVKE candidate](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-06-team-demo-pipeline.md) exercised the generated native route with
explicit `build-provenance-v1` evidence and a validation-branch signing exception. Main-only execution,
independent full-payload disk consumption and qualification remain unproved; the
candidate does not establish complete maintained-release acceptance. A local 2026-09-22 framing probe used the official Packer 1.15.4 Darwin ARM64 ZIP
(`sha256:d95ba177dd2ebb84d7d155493b4188ec2a519d2c3b041528db5b63a6aff9da80`) and QEMU plugin 1.1.6
(`sha256:3fce2e8b5c3fce0aac5f47f59b81b7ecfffd397532ecd4021ba7b6dfd2935ba6`), both matching HashiCorp's
published `SHA256SUMS`. A minimal exact-version QEMU source returned exit zero, the single 28-byte success line
on stdout, and empty stderr. This probes plugin discovery and validation framing only, not NVKE execution or disk
production.

The optional `packer.acquisitionArchive` names one exact output-directory-relative guest acquisition
carrier, distinct from the disk artifact. It affects catalog/IR/Build identity and is collected from the same
producer container before cleanup using the existing bounded archive transport. The original Packer
artifact owns both held subjects until closure. Missing, changed, unsafe or malformed selected carriers
fail closed; there is no caller-selected replacement. This field does not assert acquisition completeness
or authenticate repository origin. ADR-13 binds `guest-inventory-v1` to the producer's pre-shutdown guest
report and final QCOW2; `build-provenance-v1` supplies production evidence without an inventory.

`materials` is a one-to-one map from a source-owned binding name to another explicitly selected component in
the same output's build graph. The target may be a from-source build or a digest-pinned acquisition. Unknown,
excluded, self-referential, duplicate-target, cyclic, or omitted targets fail catalog validation or build-graph
resolution. The declaration does not create a second component graph or implicitly select producers; it adds
typed edges between the existing selected component outputs. Source-owned HCL defaults do not authorize NVKR to
infer or fetch undeclared build materials.

Compilation lowers each declared binding to the exact selected build or acquisition producer and records both
the typed binding and graph dependency. Before either driver may execute, required component outputs must be built or acquired, verified, and assembled
into a deterministic build-material manifest. By default, each v2 entry binds its source-owned binding name,
observed component name, output kind, selected target architecture, exact artifact digest, and a slash-relative
path derived from the binding name beneath a private staging root. A Packer producer may instead declare one
`materialManifest` projection with its source-owned `schemaVersion` and one producer-visible `kind` for every
declared binding. The projection must cover the binding set exactly and is a logical Build input. It changes only
the serialized schema and kind vocabulary; authenticated bytes, component, architecture, digest and deterministic
staging path remain the same. NVKR has no source-specific conditional or implicit kind translation. Binding and
component text use the display-safe canonical-text policy. Schema and kind values use the stricter
whitespace-free canonical-token policy.
Random or absolute execution-root paths never enter its canonical bytes. The manifest is a
deterministic description, not an authenticated receipt; admitted execution must derive it from authenticated
producer observations and bind the exact serialized file bytes before invoking a subprocess.

An ordinary `oci-hermetic` producer may consume that native v2 closure without another authored field. NVKR
stages the manifest at `/nvkr/inputs/material-manifest.json`, stages each exact producer output at the manifest's
`/nvkr/inputs/materials/<binding>` path, and mounts `/nvkr/inputs` read-only beside the existing read-only `/src`
source mount. The exact source-owned command reads those fixed paths and writes only beneath its declared
`writeDir`; NVKR neither appends arguments nor injects environment variables, unpacks inputs, or interprets the
producer's composition order. The build remains offline. Missing, extra, relabeled, non-regular, or changed
producer bytes fail before the toolchain container starts. This permits one selected component to compose other
selected component outputs, including a deterministic tarball or repository payload, while every material
producer retains its own build or byte-preserving acquisition semantics.

Direct Packer receives the private absolute manifest path through its declared `materialManifestVariable`; the source must
cross-check every entry's architecture against the separately supplied architecture variable. The `vm-image`
command/Make form has no admitted executable handoff and therefore cannot lower a material-bearing VM command.
An adapter may not silently reuse the ordinary-container mount contract across the different VM executor boundary,
append an argument, or inject an undeclared environment variable.

Malformed manifest schema or fields, including an absent explicit materials array or malformed digest text, fail
as `invalid-catalog`. They are description-shape failures, not missing provenance or a failed authenticated
reference verification.

Admitted direct-Packer lowering must bind only declared inputs and variables, expose the authenticated source
read-only, provide private output, log and HTTP locations, invoke `validate` and then the exact selected build,
collect the declared artifact, and recompute its exact bytes. It does not run `packer init`, fetch plugins, or
acquire source or product materials. `buildNetwork` is admitted only on a from-source `vm-image`; omission or
`none` keeps the build offline, while `default` is admitted only for direct Packer and only when the selected
Environment independently sets `runtime.buildNetworkPolicy: producer-declared`. The networked form grants egress
to the complete Packer build container, including plugins and local provisioners, and to the QEMU guest through
NAT. The `default` mode is the container runtime's default bridge, so the build can also address the host gateway
and unrelated containers attached to that bridge; it is not an outbound-only firewall. It is wrapped execution,
not authenticated acquisition or a qualified reproduction lane. A driver
may not replace a staged material with an undeclared network fetch. The catalog entry owns the pinned source and
toolchain, selected driver, exact entrypoint or Packer project and build name, artifact path, material edges, and
public Packer-variable values. These fields are logical IR v4 inputs and therefore affect Build identity.
Compilation also projects the root disk artifact directly into the named lifecycle output; it does not package
the QCOW2 as a binary bundle. This compiler result grants no execution, observation, evidence, or publication
authority.

The executable name grants no evidence lane. A Make-driven image may qualify when its exact command, staged
materials, toolchain closure, enforced isolation, output collection, disk inspection, and reproduction evidence
satisfy the same contracts as a direct Packer build. A direct Packer invocation receives no weaker controls and
no qualification merely because NVKR recognizes its driver. Networked or opaque acquisition inside either driver
remains pipeline-attested or fails qualified admission, according to the selected lane. Make also remains a valid
command entrypoint for non-VM builders under their existing contracts.

Material producers retain their own evidence scope. A package rebuilt byte-identically may carry qualified
reproduction evidence, and a byte-preserving acquisition may carry exact digest verification without an upstream
build claim. The VM-image root does not inherit either claim. Rebuilding that root from the same authenticated
closure establishes production evidence; the selected guest inventory describes the running guest before
shutdown without independently inspecting the final disk or establishing reproduction. The root remains
pipeline-attested unless ADR-07/08/14 independently admit and
compare its exact qualified disk subject.

Secret-valued Packer inputs are not public variables and may not be transported in process arguments, environment
variables, manifests, logs or evidence. The plain-image direct contract needs no such input. A diagnostic
direct-Packer `luks2` producer may explicitly declare exactly one public `luks_passphrase: changeit` variable.
That documented placeholder is a public logical input included in Build identity, not a secret reference.
Omission, duplicate bindings and other values fail capability admission without echoing their contents.
The shared pipeline admission owner enforces this before source, runtime or output work. This route admits
raw artifact retention locally or in ADR-18's build-only native ARC workflow. Native ARC publication additionally
requires effective `guest-inventory-v1` or `build-provenance-v1` evidence, with the producer's `luks2`
declaration bound through the QCOW2 wrapper and signed release metadata. Out-of-band encrypted inspection
and qualified reproduction remain closed; publication authenticates production and exact delivery bytes,
not confidentiality. The strict out-of-band publication mode is retired.

The public bootstrap disk makes no confidentiality claim, including after TPM enrollment: cloning its
LUKS payload preserves the volume key, and changing unlock slots does not rotate that key. The source audit
at `inputs/definitions/diagnostics/fde-audit.md` records retained bootstrap files, SSH key distinctions and firstboot limitations.
Secret-valued FDE still requires an authenticated file-path handoff and source-owned lifetime/retention
contract; injecting a GitHub secret cannot protect a value that upstream writes into GRUB and guest files.

Runner capacity is not part of `vm-image`. A from-source component may declare generic `buildRequirements`
using ADR-18's per-step execution contract. A `vm-image` producer must use that same generic type to declare a
complete profile: positive CPU, memory and ephemeral storage, at least one eligible runner-host platform, an
explicit KVM policy, and a positive executor timeout. That request is reusable by every builder type, changes
catalog and Plan identity, and never proves that the selected runner satisfies it. The request can constrain minimum CPU,
memory and ephemeral storage, an OR-set of eligible runner-host platforms, typed host capabilities, and the
executor wall-time budget. Runner-host platform is distinct from output target platform and the IR guest/output
platform. For `vm-image`, per-architecture toolchain pins name execution-host platforms rather than the guest
architecture. Every allowed host route needs an exact per-host toolchain pin; the scalar source fallback does
not select VM execution bytes. Compilation binds the selected host platform into logical Build identity even
when two host routes name the same OCI manifest digest. `kvm` is the first
typed capability: `required` must be exposed and requires an allowed host platform matching the resolved guest
architecture, `forbidden` must be withheld, and `preferred` retains the cross-architecture TCG route. A future
Plan compilation binds KVM or the fallback before work rather than choosing opportunistically at runtime. Build network
remains the existing IR semantic and is not duplicated in resource requirements.

NVKE host CPU, memory, storage, platform, KVM policy, and timeout requests require reviewed route measurements.
The native candidate's authored profiles do not establish a general capacity bound or organizational acceptance.
Guest vCPU, guest memory, and logical disk size are not host requests. Produced-artifact size is
an artifact and transport concern rather than a runner-capacity field.

For the [NVKE Makefile at commit `6df693a`](https://github.com/dsx-ai-factory/nvke/blob/6df693a9748a78aafdf96e1f2d03772530783487/os-image/packer/Makefile#L148-L185),
the following source-owned targets illustrate the `command` driver. Plain and FDE are separate selectable
components, not a public boolean or variant. The existing typed architecture token is resolved from the output target platform:

```text
make -C os-image/packer os-image-non-fde ARCH={{.Arch}}
  -> os-image/packer/output-non-fde/nvke-node-non-fde-ubuntu-26.04.1-{{.Arch}}.qcow2
make -C os-image/packer os-image-fde ARCH={{.Arch}}
  -> os-image/packer/output-fde/nvke-node-fde-ubuntu-26.04.1-{{.Arch}}.qcow2
```

The current NVKE release matrix realizes and publishes plain and FDE images for both amd64 and arm64. Definition
output selection records that supported matrix without duplicating components per architecture. NVKE merge commit
[`5ac0ce2389c06d0291535fb6bf0f25be8a4ca0f2`](https://github.com/dsx-ai-factory/nvke/commit/5ac0ce2389c06d0291535fb6bf0f25be8a4ca0f2)
now owns the authenticated staged-material and private-output contract in its source HCL. A maintained NVKE
component may select that `packer` driver only after the catalog carries an ADR-22-valid source pin and the exact
toolchain and material-supplier pins. That catalog choice changes the catalog snapshot and Build identity. It does
not remove or invalidate the standalone Make entrypoint. Compiler lowering
supports a direct-Packer producer with typed materials and a command producer without materials. A
material-bearing `vm-image` command/Make producer remains capability-gated. Unencrypted direct-Packer
execution and disk collection are connected locally; ADR-18/20 admit the explicit native ARC hosted
publication route, including public-bootstrap FDE with `guest-inventory-v1` or `build-provenance-v1` evidence. General hosted VM, qualified
and secret-valued encrypted execution remain unavailable. Ordinary
`oci-hermetic` producers use the admitted fixed material mount described above.
An override that changes NVKE's derived
output filename must also change the catalog artifact path; NVKR never guesses it.

The commit references in this section have distinct roles. `6df693a9748a78aafdf96e1f2d03772530783487` is the
historical `dsx-ai-factory/nvke` Make-target example above; `5ac0ce2389c06d0291535fb6bf0f25be8a4ca0f2` is the
`dsx-ai-factory/nvke` merge that introduced the staged-material contract. The current development catalog pins
`726f76944404e1106626b8333d3576bdf67b575b`, while the recorded 2026-09-23 Podman bake used the older
`de0e46bb14cae2f892677bf9e21b91a7add2f9d9` source and attempt-frozen draft NVKR bytes. The
[2026-10-01 ARC evidence](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-01-nke-arc-os-builds.md) records committed NVKR candidates
`bb6e870` and `1f989e9` executing the current NVKE pin on ARM64 and AMD64, with successful builds and boot
smoke in the unqualified diagnostic lane. Later runtime and workflow changes require their own execution proof.

The BuildKit mode declares network access and fixed rootless container settings: UID/GID 1000, unconfined
seccomp/AppArmor/system paths for user-namespace operation, the overlayfs snapshotter, no host runtime socket
and no mounted credentials. Rootless overlay mounts require a supporting kernel (Linux 5.11+ or Ubuntu,
per the pinned BuildKit rootless contract). Unsupported hosts fail; there is no native-snapshotter fallback
that silently multiplies source/toolchain storage for each Dockerfile step. No `/dev/fuse` device is required.
Authenticated source is transported into an attempt-owned volume with its permission bits preserved.
A fixed offline preparation stage changes ownership only inside the private volumes to the builder's
UID/GID; it does not run producer commands or change host-source permissions. The build mounts source
read-only and writes to a separate private volume. After build exit, the declared output crosses the bounded
archive transport back to the host collector and is re-hashed and imported as an exact OCI export. The package inspector verifies the
image manifest, platform, config and compressed/uncompressed layer identities. Neither those checks nor a
signed production predicate claim hermeticity, independent reproduction, or qualified execution. Qualified
and direct in-container execution reject this mode before source work.

The versioned `rootless-nested-build-v1` profile governs NVKR's own entitlement grant
and identity. A catalog component named `qcow-imager-amd64` or `qcow-imager-arm64`
must request it through `buildKitProfile`, and the Environment must independently
allow it through `runtime.buildKitProfiles`. The scope is component-name based, not
a restriction to a particular catalog or source repository. Both request and matched
grant enter logical Build identity; the Environment enters Plan identity. Unknown,
omitted or unmatched grants cannot enable NVKR's grant. Standalone compilation without
an Environment refuses producers requesting this profile. Producer command text is
reviewed and bound into Build identity. Catalog and IR validation check BuildKit
producer argv case-insensitively for `security.insecure`,
`--allow-insecure-entitlement` and `BUILDKITD`. Only `security.insecure` is exempt:
the catalog component must request `rootless-nested-build-v1`, and the IR node must
request it with a matching grant. This permits the client's `--allow security.insecure`
opt-in. The other two tokens remain forbidden for every producer, including granted
ones: only NVKR sets daemon flags. The refusal uses `NVKR-E-INVALID-CATALOG` with
the message `rootless BuildKit command for "<component-or-node>" contains forbidden token "<token>"`,
using the canonical token spelling above.
The lint covers both `buildCommand` and every `buildCommandByPlatform` command.
Catalog `{file: ...}` operands are inlined before validation and therefore linted.
This is a command-text lint, not shell interpretation. It does not inspect anything
read at build time: source-tree files, patches, Dockerfiles or image contents.
A command can still construct equivalent strings, configure its own daemon
or invoke rootlesskit without this profile. This declarative gate and lint do not
contain those capabilities; the outer rootless container remains the security boundary.

The profile is admitted for native Linux Docker execution, locally or on an admitted hosted
runner. Podman is refused at compilation. Before source fetching, the executor
authenticates the pinned service on a same-architecture daemon, then probes user,
mount and network namespaces with networking disabled. The service image may be
materialized before that probe. The probe starts rootlesskit from a shell inside the
container. On the one Ubuntu 24.04 host exercised, which restricts unprivileged user
namespaces, executing rootlesskit from the initial shell allowed the host profile to
apply; launching rootlesskit directly was refused, despite the container's unconfined
AppArmor setting. Hosted runners have not yet been exercised with this probe. The probe exercises the outer container, not a
BuildKit build step; it runs before each fetch in the build and again at build admission.
An opaque process-local receipt binds the exact instruction and observed image/runtime;
launch reauthenticates the image without pulling. A passing probe does not guarantee
the inner build will succeed.
Source materialization, private-volume preparation, build execution and output
collection share a fixed 90-minute cap (or the caller's earlier deadline);
expiry reports `NVKR-E-TIMEOUT`, while cleanup uses its independent bounded
context. Initial service-image preparation and the admission probe run before
that cap. Before each fetch, each nested producer in that build receives its own admission check; the selected
producer is checked again at build admission. Initial preparation for each check is bounded by ten
minutes or the caller's earlier deadline; expiry reports `NVKR-E-TIMEOUT`.
Each probe run has its own one-minute limit (or the caller's earlier deadline).
Reauthentication within the probe consumes that one-minute budget; probe expiry
reports `NVKR-E-TIMEOUT`, even if the namespace command has not started. Probe
reauthentication does not pull; after probe expiry, independently bounded cleanup
may continue before admission returns.
The 90-minute cap is not configurable through the Definition or Environment;
changing it requires updating the executor's
`nestedBuildDeadline` constant and this contract.

**Security boundary:** the unchanged outer rootless container is the only enforcement
boundary. In the pinned BuildKit service, `security.insecure` gives the inner step
the full capability set in its rootless user namespace, removes seccomp filtering
and masked/read-only `/proc` mounts, and permits mounts and nested user/mount/network
namespaces. Device-node creation is still refused. To the host, the step remains
UID 1000 and its subordinate UID range. NVKR adds no outer privileged flag, host
runtime socket, device, credential or sysctl grant. Source and output retain their
private bounded transport.

Nested BuildKit builds use the default container network: BuildKit nodes are exempt
from the Environment's `offline-only` build-network policy. Tool construction inside
the Run, authentication of the complete pinned package closure, bounded acquisition
retries and an offline final build are recipe obligations that this admission path
does not enforce. The declared regular EFI file is inspected by the imager package
owner before consumption. The qcow-imager experiment uses this profile for native
Linux AMD64 and ARM64 builds. One local Run on each architecture completed and
passed imager inspection. The AMD64 Run predates the current AMD64 producer:
adding ARM64 support changed the shared scripts in its Build identity.
These are diagnostic results, not hosted Run or boot evidence.
This experiment is the first producer recipe using this profile, and its own security
review is still open. No maintained Definition selects it, and none may select it until
that review's outcome is recorded here. The review must account for `ResolveBuild` and
SBOM identity recomputation: both currently use standalone compilation and cannot
reproduce a granted graph.

A wrapped build makes no NVKR hermeticity claim and requires neither builder-profile preflight nor bit-identity
comparison in v1. Fuse build, re-hash, Run record, publish, sign, and verify into one job for large artifacts,
preserving that exact order. Fetch privately held inputs first using a read-only credential; no credential may
reach the build phase. Registry/OIDC credentials appear only after build exit and recorded observation.
Prefer a pinned privileged container to an unpinned host build. The renderer must reject undeclared privilege,
network, or credentials during build before output. An external reusable workflow is not a pinned entrypoint.

Optional `embeds` declares the upstream producer's component metadata for a qualification cross-check against
its version manifest **at the pinned commit and tree**. The declaration has `manifest` (a repository-relative
YAML/JSON path), `path` (a bounded document selector), and an explicit `members` map. Each authored member has
an exact string `version` and optional paired `repo`/full-commit source identity. The selected upstream map
must contain exactly those names, with each value either a string version or a closed object containing
`version` and optional paired `repo`/`commit`; missing, extra, duplicate, unknown or disagreeing fields fail.
An explicit empty declaration passes only against an empty selected upstream map. The existing bounded
pinned-Git adapter reads those exact source bytes; a current working checkout or mutable branch is not evidence.

Qualification does not require an `embeds` declaration, including for `vm-image`, BuildKit and default-network
source producers. Omission is `not-applicable`; an explicitly authored declaration must pass the strict check
above, including refusal of a missing or invalid referenced manifest. The catalog owner issues a receipt
bound to the catalog snapshot and exact selected producers, without artifact, execution, inspection or signing
authority. Lifecycle joins that receipt to the complete candidate.

The check compares raw pinned upstream metadata. It does not apply catalog patches, build arguments, Packer
variables or material substitutions, and therefore cannot establish effective customized composition or installed
contents. A new upstream component manifest is not an MVP prerequisite. Exact source, patch, configuration and
material identities remain part of the build/evidence contract, alongside signatures, provenance and complete
output membership. ADR-13's `build-provenance-v1` mode binds live producer/material evidence and records
inspection as not performed. Maintained `guest-inventory-v1` additionally binds a pinned offline Syft
report from the running plain or FDE guest to the final QCOW2. The strict and installed-package
out-of-band modes are retired. Guest inventory does not establish final-filesystem equality or
material/file correspondence. Embedded-software correctness and runtime validation
remain the upstream build owner's duty. ADR-22's future curated-set derivation remains deferred.

## Consequences

**Positive**
- `from-source` retains two strong-guarantee sub-types and adds a capability-gated VM-image authoring type;
  `prebuilt` remains the weak lane.
- Hard-to-reproduce upstreams become buildable via Nix without changing the trust model.
- Builder-type selection does not weaken the existing verification, attestation, or CI-adapter contracts;
  disk evidence, canonical delivery, and publication contracts are owned by ADR-13, ADR-14, and ADR-20.
- NVKR becomes builder-agnostic — additional builder types plug in at the same seam.

**Negative / costs**
- Nix build isolation under least-privilege needs a spike and may require a documented, profile-tracked privilege
  concession.
- A build using `nix` requires an operator builder profile that *provides* Nix at the pinned version — a higher
  bar for those operators.
- The builder profile and reproduction tuple gain builder-type-aware fields (ADR-07).

**Neutral**
- `buildDigest` changes for any component moved to `nix` — by design; a builder switch is a new build.

## Alternatives considered

- **Keep a single OCI-hermetic substrate.** Rejected — insufficient once Nix is required for repeatable
  environments and Kubernetes builds.
- **Link Nix into the core.** Rejected — violates the Apache-2.0 linkage constraint.
- **Nix-only.** Rejected — loses the environment-agnostic goal and the prebuilt/no-compile lane.
- **Model "Nix as environment" as a separate builder type.** Rejected — mode-explosion across the runner and CI
  backends; folded into `oci-hermetic` as a toolchain source instead.

## De-risking spikes

1. **Nix-in-container reproducibility & isolation** — prove a Nix build reproduces bit-identically **offline**,
   **sandboxed**, under **least-privilege** in a pinned container; record the minimal privilege set.
2. **Locked-closure pre-fetch & air-gap** — prove the locked flake closure can be pre-realized or mirrored and the
   build runs offline against it, byte-stably.

## Implementation note

The change is localized to a single build-execution seam: a per-component builder attribute on the build step, a
builder dispatch in the runner, and the one shared CI-lowering path. Because every backend lowers through that one
path, the local-vs-emitted byte-identity contract is preserved.

## Follow-ups

- **ADR-07:** `engineClass` gains `nix`; the builder profile gains a "provided builders" declaration plus the Nix
  version and privilege fields (fail-closed).
- **ADR-08:** the two-machine bake-off covers `nix` components.
- **SADD / design notes:** update *Design Alternatives* to reflect pluggable builders rather than a single chosen
  substrate.

## Acceptance evidence

Current module evidence in `pkg/nvkr/buildgraph/nix_test.go`, `pkg/nvkr/buildgraph/prebuilt_test.go`, and
`pkg/nvkr/pipeline/pull_test.go` is partial. Acceptance requires an offline least-privilege execution of one real
Nix component and a test proving that byte-preserving acquisition has no profile while a deterministic
repackaging step changes the build graph and binds its output to the measured builder profile.
