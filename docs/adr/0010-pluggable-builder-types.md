# ADR-10 — Pluggable builder types (OCI-hermetic · Nix · VM image · prebuilt)

- **Decision status:** Accepted (2026-11-14); the revised `nix` builder text (Nix terms, §2, §4, §6–§9, §11,
  the `nix` lane rule, rejected alternatives and acceptance criteria) is proposed for maintainer review.
- **Implementation maturity:** The revised Nix builder is unimplemented. Remote builds are deferred.
  Implementation and test evidence do not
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

### Nix terms

The `nix` sections below use Nix's own vocabulary:

- **Derivation:** Nix's build recipe for one package. It names the exact sources, the build steps and every
  dependency's derivation. Its path contains a hash of all of that, so two builds with the same derivation path
  have the same complete recipe.
- **Store path:** where a built package lives, under `/nix/store`. For an ordinary derivation its name is
  derived from the derivation, not from the built bytes, so equal store paths mean equal recipes; equal bytes
  are proven separately by the path's **NAR hash** (the hash of its canonical archive form). A fixed-output
  derivation's path is instead derived from its declared content hash.
- **Closure:** a store path together with every store path it references, transitively. A dynamically linked
  Nix-built program works only with its closure present.
- **Sandbox:** Nix runs each build step in its own Linux namespaces. The step sees only its declared inputs and,
  unless it is a fixed-output derivation, has no network.
- **Fixed-output derivation:** the one kind of step allowed to use the network, for downloading sources. It
  declares the hash of what it downloads, and Nix rejects anything else.
- **Substituter (binary cache):** a service that supplies store paths. Nix checks whether it can
  accept a path under the store's trust policy.
- **Flake and `flake.lock`:** a flake is a repository's Nix entry point; `flake.lock` pins the revisions of the
  other repositories it pulls in.

An earlier draft of this ADR treated Nix like any other compiler: run it inside NVKR's pinned container, cut the
network, and identify the build by hashing a lock file. Nix already provides isolation (the sandbox), identity
(the derivation path) and dependency transport (binary caches). §2 and §4–§9 use those mechanisms instead of
wrapping them, and the rejected alternatives record why each earlier choice did not hold.

## Decision

Adopt a **builder abstraction**: one intermediate representation (IR), many builder types — the build-execution
analogue of "one IR, many CI adapters." NVKR runs Nix as the external `nix` command and never compiles Nix's
libraries into the `nvkr` binary. Nix is LGPL-2.1, and the SRD requires that `nvkr` ship under Apache-2.0 with
only compatibly licensed code compiled into it; the Go modules it does compile in meet that requirement and are
listed in `THIRD_PARTY_NOTICES.md`. Every other external tool (cosign, Packer, BuildKit) is treated the same way. A `nix`
build is treated as an ordinary Nix build: Nix's own sandbox provides build isolation, and NVKR does not wrap the
`nix` invocation in its OCI toolchain container. Nix can enter the reproducibility boundary only after its
execution and observation adapters pass acceptance.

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

2. **What a `nix` component is.** Each component selects a package from its **catalog flake**.
   The catalog's `flake.nix` sits beside `registry.yaml` and `pins.lock.yaml`. Each catalog locks
   its own flake inputs, including any shared Nix code, in a committed `flake.lock`. Only a flake
   with no inputs may omit that file (ADR-22 §9).
   - **What the catalog declares.** The component names one package attribute, such as `nvke-agent`, and its
     platforms. It declares no build command, flake reference, lock digest or toolchain image; §4–§8 derive
     all of those.
   - **Where packages come from.** An upstream that ships its own flake is an input of the catalog flake, and
     the catalog flake re-exports its package, optionally overriding it. An upstream without a flake is a plain
     source input, and Nix expressions in the catalog directory package it. Either way the catalog's
     `flake.lock` pins the flake inputs for the whole catalog. Pure evaluation can also fetch a source
     whose hash is in the expression itself, for example with `builtins.fetchurl`.
   - **Platforms.** Each declared platform maps to a Nix system (`linux/amd64` → `x86_64-linux`, `linux/arm64`
     → `aarch64-linux`), and NVKR builds `packages.<system>.<attribute>`. Each architecture builds natively on
     a runner of that architecture; cross-compilation and emulated builders are not admitted. The
     `packages.<system>` name is only a convention, so NVKR also checks that the evaluated derivation's own
     `system` matches the runner. This checks where the builder runs. It cannot establish the architecture
     of a binary the builder produces.
   - **What it produces.** The package's store path and its runtime closure (§6).

   A toolchain image that happens to be built with Nix outside NVKR is not a `nix` component: an
   `oci-hermetic` build pins it by digest like any other toolchain image. The builder-type set stays small and
   closed.

3. **Granularity: per-component.** Each component declares its builder type, and one Run or Release may
   contain `nix`-built components beside components from other builders; verification is builder-agnostic
   (§5). Build edges between them run one way only (§11): a non-Nix producer may consume a `nix` closure, but a
   `nix` build never consumes a non-Nix NVKR output.

4. **Identity.** A component's Build Digest must change whenever anything that decides its output changes.
   For that reason each builder contributes **pins** to the digest. For `oci-hermetic` the pin is the toolchain
   image digest.

   For each Nix component and platform, `catalog pin` records the derivation path and sorted names
   of the outputs Nix selects by default in `pins.lock.yaml` (ADR-22 §9). Those pins, the package
   attribute and the system contribute to the Build Digest.
   For example, changing `meta.outputsToInstall` from `out` to `dev` can leave the derivation unchanged
   while selecting a different artifact. Before building, evaluate the defaults again and reject drift in
   either the derivation or the selection. Request the pinned names explicitly with Nix's `^out,dev`
   syntax when those are the selected outputs.

   The proposal covers input-addressed packages and ordinary fixed-output dependencies. Experimental
   `ca-derivations` remain outside its scope.

   Switching a component to another builder changes its pins and therefore its Build Digest; no authored build
   object or variant classifier is involved.

   For a lowered `vm-image`,
   its selected producer form, exact source-owned entrypoint, declared variable and material bindings, pinned
   toolchain closure, and output contract are likewise build-semantic inputs.

5. **Verification is builder-agnostic and subject-scoped.** Verify recomputes and compares the exact **artifact
   digests** covered by the requested claim and is indifferent to how each artifact was produced. A dependency's
   reproduced digest cannot satisfy its consumer's subject. The trust, attestation, and verification model is
   therefore unchanged; a builder type is only a new way to *populate* a build step.

6. **Uniform invocation.** All builders are invoked through the **same lowering path**, so the local runner and
   every CI backend emit an identical, byte-comparable invocation. For `nix`, NVKR owns the complete argument
   vector; a `nix` component has no authored `buildCommand`, so the executed command cannot build something other
   than the declared attribute. NVKR invokes the runner's Nix against the catalog flake tree from the
   authenticated catalog snapshot (ADR-22 §9). It excludes `pins.lock.yaml` and evaluates the
   local `path:` reference with `?lastModified=1`. It passes `--no-update-lock-file` even for a
   flake without inputs. It reads the output map from `nix build --json` and places
   `--out-link` in the Run workspace to retain the selected outputs through observation and export.

   **The artifact covers the selected outputs and their full runtime closure.** A program may depend
   on an interpreter, libraries and scripts elsewhere in the store. Declaring `artifactPath` for a
   `nix` component is a catalog error.

   The closure manifest maps each pinned output name to its root path. For every path in the closure,
   it lists the path, NAR hash and references. Sort the entries and references and serialize them
   through the canonical codec. Verify the roots against the pinned derivation and selection, then
   compare membership, references and hashes with Nix's recursive path information. Use
   `nix store verify --recursive` to check the contents against those registered hashes.
   Host dependencies such as the kernel or `/etc` remain outside the closure.

   The closure-manifest digest is the only released identity; the output store path is a field inside the
   manifest. How released closures reach consumers outside CI is deferred to ADR-20; the CI cache is not a
   publication target. Consumers evaluating the release use the same catalog snapshot and
   `path:` reference with `?lastModified=1`. Matching store paths alone cannot establish byte
   equality. Consumers compare the contents against the manifest's NAR hashes.

7. **Hermeticity and substitution.** Nix's sandbox denies network to every derivation except fixed-output
   derivations, whose outputs must match their declared hash. That is the enforced network boundary for a `nix`
   build; NVKR does not add a separate offline container around it. Substitution is an Environment decision, not
   a flake decision:
   - In single-user mode (§8) the Environment declares an ordered list of substituters and a set of trusted
     public keys, and NVKR writes exactly those with `require-sigs = true`. Nix does not pair a key with a
     substituter: a path from any listed substituter is accepted when any listed key signed it.
   - In daemon mode (§8) the daemon's own substituters and keys apply by default; an untrusted client cannot
     change the key set. The Environment may declare a substituter list to narrow the daemon's, and NVKR passes
     it. An entry the daemon does not allow fails admission, where the daemon itself would only drop it with a
     warning. If the Environment requires a particular key set, the daemon's declared set must match it
     before admission. Nix enforces the policy when importing paths.
   - In either mode the flake's `nixConfig` is ignored (`accept-flake-config = false`), so no input can add a
     cache.
   - Nix decides whether to build, substitute or reuse each dependency. It checks signatures where
     required and verifies fixed-output sources against their declared hashes. An empty substituter list
     stops new downloads from caches. It leaves previously imported paths available in the local store.
     Changing the cache list does not change a component's derivation or Build Digest.
   - Check the selected target paths in the local store before preparing dependencies. If all are
     valid, root them and reuse the result without fetching missing build inputs. On a miss, realize
     and root the dependencies first. Request the target with substitution disabled (`substitute = false`).
     In a shared store another build can finish after the initial check. A miss alone cannot establish
     fresh construction.
   - CI jobs share store paths through an internal Nix binary cache signed with a CI key. The cache can
     hold a library once and serve it to many jobs. The selected producer's receipt identifies the artifact
     a consumer may use (§11). The CI cache stays private to the pipeline.

8. **Build isolation.** A `nix` build requires the Nix sandbox to be active, in either admitted execution mode:
   - **Daemon mode** on a runner host: the multi-user daemon is part of the runner's trusted computing base, like
     the container daemon in ADR-07 §3. The runner's user must not be a `trusted-user`, because a trusted client
     can override sandbox, substituter and key settings per command. The build-side settings are the daemon's:
     an untrusted client can neither set nor read them, and the daemon has no operation that reports its
     configuration. Before any build NVKR establishes each setting in one of three ways:
     - **Queried:** the Nix version, and that the client is untrusted (`nix store info --json`).
     - **Probed:** a per-Run probe derivation carrying a nonce, so that no store or cache can already hold its
       output, must find no network or undeclared host paths. This tests that invocation. It cannot
       establish the fallback policy or rule out every host mount. The daemon must reject an unsigned
       input-addressed nonce output for lack of a trusted signature. A fixed-output source would not test
       `require-sigs`. Each Environment-declared substituter must be accepted without the daemon's
       untrusted-substituter warning.
     - **Declared:** the trusted key set, sandbox and fallback settings, effective `sandbox-paths`, build users,
       `pre-build-hook` and `experimental-features` are declared in the operator's builder profile.
       NVKR compares that declaration with `/etc/nix/nix.conf` and fails on any disagreement. The
       comparison catches drift on a host whose file matches the running daemon; it does not prove the match,
       because the daemon may have been started with other options or not restarted after an edit. An operator
       who needs every setting observed uses single-user mode.

   - **Single-user mode** as root inside a CI runner container (for example a NixOS image, or an Ubuntu image
     with Nix installed). NVKR writes the complete configuration and never inherits the image's `nix.conf`,
     which in common images disables the sandbox. The sandbox is nested inside the runner container, so the
     container must be granted the privilege to create the sandbox's namespaces, which a default Docker or
     Kubernetes container does not have. The exact grant — capabilities, seccomp and AppArmor profiles, or
     privileged mode — is the mode's **container privilege set**.

   Use a pinned Nix client supporting `path-info --json-format` (Nix 2.33 or later). For pinning and
   building, run the client noninteractively with clean configuration and data directories. Exclude
   inherited settings and saved flake approvals, set `allow-unsafe-native-code-during-evaluation = false`
   and keep the shared store available. Apply the same evaluation settings during verification.

   In both modes NVKR requires `sandbox = true`, `sandbox-fallback = false` (the default silently disables the
   sandbox when it cannot be created), the pinned version's default `sandbox-paths`,
   `allow-import-from-derivation = false`,
   `accept-flake-config = false`, `require-sigs = true`, no `pre-build-hook`, and pure evaluation. A
   `pre-build-hook` can add host paths to one chosen derivation, so the sandbox probe would pass while the
   target sees more. Build steps must run as
   unprivileged build users, never under the uid of the Nix process: `build-users-group` is non-empty or
   `auto-allocate-uids = true`. A root single-user install with neither runs every build step as root. A host
   that cannot satisfy these settings fails capability admission; there is no unsandboxed fallback. The execution
   mode, Nix version and these settings are builder-profile fields (ADR-07). Single-user mode observes them all,
   because NVKR writes the configuration; daemon mode queries, probes or declares each one as listed above. The
   sandbox probe runs in both modes. The container privilege set is a fail-closed builder-profile field in single-user mode: a Nix
   runner route (ADR-18 §6, deferred) must admit the exact set, and a container granted a different set fails
   capability admission.

   **Where builds run.** The sandbox probe covers one host. NVKR passes `--builders ''` on every
   invocation that can start a build, including the probe, dependency builds and rebuilds. This gives
   Nix's built-in remote build helper an empty worker list for that invocation. Operators can keep
   remote builders configured for other work, and Nix can still fetch dependencies from binary caches.
   Separate CI jobs can run on different admitted hosts.

   **Operator trust assumption.** If the operator replaces Nix's built-in helper, the operator must
   ensure the custom `build-hook` honors the empty worker list. NVKR does not inspect that hook or
   parse the machines file. A hook that ignores the flag could dispatch work to a host outside the
   probe's scope. Such a configuration is unsupported and NVKR cannot detect it from the local probe.

   **Remote execution is deferred.** A future profile could let Nix schedule work across approved workers.
   It would need to authenticate each worker, check its isolation before dispatch and record which worker
   ran each derivation, including any further delegation. Worker selection belongs in Run evidence. Moving
   a build between workers that satisfy the same profile must not change the catalog or the Build Digest.

   Check the effective `sandbox-paths` after applying any `extra-sandbox-paths` entries. Additional host
   mounts, `impure-derivations` and `recursive-nix` fail admission in either mode. Operators can still use
   `post-build-hook` to upload registered outputs to a cache.

9. **Build inputs and reproducibility.** A compiler can affect the output without appearing in its runtime
   closure. For this reason NVKR also records the target's input sources and the selected outputs of its
   direct input derivations, including each such output's runtime closure. These paths form the **realized
   build-time input closure**. For example, when Nix downloads a compiler, NVKR records the compiler and
   its runtime libraries. It need not fetch the tools that originally built the compiler.

   Use `nix derivation show` to identify the inputs. Keep the realized inputs rooted until NVKR records
   their paths and NAR hashes with `nix path-info --recursive --json --json-format 1`. Nix enforces
   store trust. NVKR does not infer where a path came from or which key admitted it.

   An ordinary Run can reuse a valid target. The input record describes the current store. A compiler
   used in the original build may have been collected or replaced. Record any gaps explicitly and never
   reconstruct the original inputs by fetching replacements. Without evidence of fresh construction,
   the Run makes no claim that it built the target from the measured inputs.

   For the `--rebuild` diagnostic in ADR-08 §4, start with two isolated stores without the target. The first builds
   it and exports the reference closure. In the second, realize and root the build inputs before importing
   the reference. Verify input contents in both stores with `nix store verify --recursive` and compare the
   recorded paths and NAR hashes. Stop on missing or differing inputs. Keep the inputs rooted through
   the rebuild.

   Import the reference into the second store and verify it against the first manifest (§6). Run
   `nix build --rebuild --keep-failed` for the pinned selection. Nix compares rebuilt outputs with
   registered outputs. Reading the store afterward returns the reference, so report the target check
   separately from any independent closure comparison. Investigate differing outputs with diffoscope
   and record the findings under ADR-08 §3.

10. **Catalog adoption.** Acceptance requires demonstrating `nix` on at least one real component; that capability is not yet implemented. Which components a given catalog builds with Nix is a **catalog-content** decision, not part of
    this ADR.

11. **Composition: edges run one way.**
    - **Nix to Nix** happens inside the catalog flake. A package that needs another Nix-built package references
      it directly, and the derivation graph records the edge. For example, a host component that delivers a
      chart and an image builds both as flake dependencies, not as separate NVKR outputs.
    - **Non-Nix to Nix** is not admitted. A `nix` build takes no NVKR material (described under the disk-image
      contract below); anything it needs is a dependency inside the flake. This keeps every `nix` derivation
      path pinnable in advance (§4).
    - **Nix to non-Nix** is admitted. A `nix` closure may be a material of another producer, such as a VM image
      that installs node components. Before using the material, the consumer authenticates the closure
      manifest against the selected producer attempt's receipt, checks the roots and membership (§6),
      and verifies each path's NAR hash against the manifest. The consumer keeps the imported roots
      live from verification through final use. Nix transfers the paths via the CI binary cache.
      A valid cache signature alone cannot identify the selected producer.

### Source lanes for v1 production

Each component has exactly one declared production source lane, separate from the qualified builder taxonomy:

| Lane | Contract |
|---|---|
| `hermetic-build` | Pinned source commit/tree and pinned toolchain (a container image digest, or for `nix` the derivation path and selected output names); enforced build network denial (for `nix`, the Nix sandbox, with the checked network uses in ADR-09 §5) |
| `wrapped-build` | Pinned external entrypoint at a pinned commit, inside a pinned container with declared network and privilege |
| `acquired` | Digest-pinned upstream bytes; no build claim |

The lane must agree in provenance, Release membership, evidence records, and milestone scope. Unknown or
indeterminate lanes are definition errors. The `buildkit-rootless` builder implements the wrapped-build lane
for OCI-export archives on the admitted Docker or Podman runtime, locally and in generated lifecycle Runs. The direct-Packer VM route has the separate contract below. Other wrapped adapters and
qualified Nix execution remain deferred; the superseded container-based `nix` dispatch still exists on the local
runner until the catalog-flake model replaces it. A `nix` component belongs to the `hermetic-build` lane only when §8's admission
passes, sandbox probe included; its network use is the defined exception in ADR-09 §5. It has no wrapped-build
form, so a runner that fails admission does not build it at all. A component may select its own digest-pinned toolchain image while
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
- A `nix` runner must provide an active Nix sandbox. When CI runs in containers, the container must be granted
  the §8 container privilege set to create the sandbox's namespaces. Dropping NVKR's toolchain container does
  not remove that cost; a host runner in daemon mode does not pay it.
- A build using `nix` requires an operator builder profile that *provides* Nix at the pinned version with the
  §8 settings — a higher bar for those operators.
- A shared store can retain dependencies imported under an earlier cache policy. Removing a cache
  affects future substitutions. It does not invalidate those paths.
- A `nix` artifact is consumed through Nix: its consumer needs a Nix store, delivery outside CI is deferred to
  ADR-20, and a standalone file cannot be extracted from it. A program that must run without Nix needs a different producer.
- Bit-for-bit reproduction is a per-component goal, not a property Nix grants; components reach the qualified
  claim one at a time.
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
- **Run Nix inside NVKR's pinned OCI toolchain container with `--network=none`.** Rejected — the container
  put a second nesting layer around the Nix sandbox, so every runner needed the privilege to create the sandbox
  inside a container, including a host runner whose daemon needs none. `--network=none` duplicated the network
  denial the sandbox already enforces per derivation, and it blocked substitution. When CI itself runs in a
  container, Nix runs there directly in single-user mode with the sandbox on (§8). That container still needs
  the §8 container privilege set: removing NVKR's container removes a layer, not that cost.
- **Single-user Nix with the sandbox off as a fallback.** Rejected — it exposes host paths and network to every
  derivation and is the weakest available configuration.
- **Disable all substitution.** A cold store would have to build the entire bootstrap toolchain.
  Nix can instead fetch dependencies under the configured store policy (§7).
- **A per-component flake reference and authored lock digest.** Rejected — a second source of truth beside the
  catalog source pin, and a hash of `flake.lock` is not a closure identity. The catalog flake plus a pinned
  derivation path replaces both (§2, §4).
- **One flake at the repository root for every catalog.** Rejected — catalogs are independent pin cohorts, and
  one shared `flake.lock` would move every catalog's toolchain when any one catalog bumps an input. It also sits
  outside every catalog directory, so no catalog identity would cover its bytes without adding its digest to
  every catalog, which changes every `catalogDigest` on any flake edit (§2).
- **Configure substituters in the flake's `nixConfig`.** Rejected — honoring `nixConfig` lets any flake input
  add caches and keys; the Environment owns substitution (§7).
- **An authored `buildCommand` for `nix` components.** Rejected — the executed command, not the declared
  attribute, would decide what is built (§6).
- **Copy one file out of the store via `artifactPath`.** Rejected — unless statically linked, a Nix-built file
  references other store paths and breaks outside its closure (§6).
- **A self-contained archive of the full closure per component.** Rejected — it repeats shared paths such as
  the C library in every component's artifact, and duplicates what the CI binary cache already carries. The
  closure manifest pins the same bytes by NAR hash (§6).
- **Pass non-Nix NVKR outputs into a `nix` build as materials through a flake input override.** Rejected — the
  derivation path would depend on digests known only after their producers run, so it could not be pinned in
  advance. Such inputs become flake dependencies instead (§11).

## Implementation note

The change is localized to a single build-execution seam: a per-component builder attribute on the build step, a
builder dispatch in the runner, and the one shared CI-lowering path. Because every backend lowers through that one
path, the local-vs-emitted byte-identity contract is preserved.

## Follow-ups

- **ADR-07:** `engineClass` gains `nix`; the builder profile gains a "provided builders" declaration plus the Nix
  version, execution mode and §8 effective-settings fields (fail-closed).
- **ADR-09:** `nix` reproduction and production provenance record locked flake inputs, fixed-output
  dependencies and the observed input paths and hashes described in §9.
- **ADR-18:** a Nix execution route needs its own explicit admission, including the container privileges the
  sandbox needs on native AMD64 and ARM64 runners; none exists yet.
- **ADR-20:** decide how released `nix` closures and their manifests reach consumers outside CI; the CI binary
  cache is not a publication target (§6–§7).
- **ADR-22:** the catalog flake lock and per-platform derivation and output pins (§9 there).
- **ADR-08:** the Nix target rebuild is diagnostic. Publisher qualification still requires an
  independent comparison of the complete artifact on two machines.
- **SADD / design notes:** update *Design Alternatives* to reflect pluggable builders rather than a single chosen
  substrate.

## Acceptance evidence

Current module evidence in `pkg/nvkr/buildgraph/nix_test.go`, `pkg/nvkr/buildgraph/prebuilt_test.go`, and
`pkg/nvkr/pipeline/pull_test.go` is partial. The existing `nix` catalog and IR fields (`flake.ref`,
`flake.lockDigest`, `flake.image`, an authored `buildCommand`, a required `artifactPath`) and the
container-based dispatch predate §2–§8. The proposed catalog flake model supersedes them.

On 2026-12-30 we tested Nix 2.34.9 directly in two Linux ARM64 containers with separate stores on
one VM. An untrusted client used the coordinator's daemon and Nix's built-in SSH build helper. With
`--builders ''`, the probe and an uncached dependency built locally, and a signed file cache still
served a dependency. A derivation requiring a feature available only on the worker failed locally.
Removing the flag let the same derivation build on that worker.

Each sandbox could read a test file naming its host. A local `--rebuild` matched the local reference
and detected the deliberate difference from a remote reference. This exercised Nix routing and output
comparison. The extra test mount and container privileges were specific to the experiment. NVKR
integration, runner isolation and a comparison across separate machines remain untested.

For each proposed execution mode, build a real component from a catalog flake and check the following.

- With Nix's built-in helper, confirm that a remote worker can take a test build. Then run NVKR with
  that worker still configured and verify that the probe, uncached dependencies and target build locally.
  In daemon mode use an untrusted client. Confirm that binary cache downloads still work.
- Reject a runner that cannot create the sandbox. In daemon mode, also test the probes against a daemon
  with the sandbox disabled and one with `require-sigs` disabled.
- Test a manifest with the correct member set but an incorrect reference list.
- Change only `meta.outputsToInstall` and reject a stale selection. Vary checkout timestamps and check
  that the same catalog evaluates to the same pin. Exercise inherited client approvals in both modes.
- Check that the evaluated derivation path matches its pin. Start with the target available only in a
  configured cache and confirm that Nix builds it. Repeat with a valid local target and allow reuse.
- Check that garbage collection cannot remove inputs during measurement. Reuse a target after collecting
  its compiler and confirm that the record makes no claim about the original compiler bytes.
- Reject a valid closure from a different attempt, an unrelated root and a partial set of outputs.
- Transfer the closure through the CI binary cache and verify each path's NAR hash against the manifest.
- Measure the second environment's inputs before importing the reference. Check that matching inputs
  and outputs pass `--rebuild`, a varying output fails, and a changed dependency stops the comparison
  before the import.

Separately, prove that byte-preserving acquisition has no profile and that deterministic repackaging
changes the build graph and binds the output to the measured builder profile.
