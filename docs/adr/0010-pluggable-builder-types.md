# ADR-10 — Pluggable builder types (OCI-hermetic · Nix · VM image · prebuilt)

- **Decision status:** Accepted (2026-11-14); the revised `nix` builder text (Nix terms, §2, §4, §6–§9, §11,
  the `nix` lane rule and the `nix` rejected alternatives) proposed for maintainer review.
- **Implementation maturity:** Tracked separately in `reconciliation/README.md`; implementation and test evidence do not
  constitute governance ratification.
- **Acceptance-test maturity:** Tracked separately in `reconciliation/README.md`; green unit tests alone do not
  establish end-to-end conformance.
- **Deciders:** njhensley
- **Index:** ADR-10 in the consolidated NVKR ADR set.
- **Relates to:** ADR-07 (reproduction identity & builder profile), ADR-08 (bake-off gate).

- **Scope:** The numbered builder contract is for qualified execution; the later Decision sections define v1
  source lanes and disk compilation. Unencrypted direct-Packer execution is admitted locally and through
  ADR-18's explicit native ARC pipeline-attested route. Qualified Nix/VM execution, general hosted VM
  adapters and general fused large-output wrapped jobs remain capability-gated. Direct-Packer LUKS2 with the
  explicit public bootstrap value below is admitted for raw diagnostics and native ARC build-provenance publication. The BuildKit lane and
  strict/NVKE disk evidence modes retain their separate contracts.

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
- **Substituter (binary cache):** a server holding already-built store paths, signed by a key. Nix can download
  a path from it in place of building it when the signature is trusted.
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

2. **What a `nix` component is.** A `nix` component is one package built by Nix from its catalog's
   **catalog flake**: a `flake.nix` and `flake.lock` inside the catalog directory, beside `registry.yaml` and
   `pins.lock.yaml`, that hold all of that catalog's Nix packaging. Each catalog that has `nix` components has
   its own catalog flake, so it stays an independent pin cohort: it locks its own nixpkgs and moves when its
   owner bumps it. Nix code that several catalogs share is a flake input each of them pins in its own
   `flake.lock`, as `shared/` declarations are imported by digest today.
   - **What the catalog declares.** The component names one package attribute, such as `nvke-agent`, and its
     platforms. It declares no build command, flake reference, lock digest or toolchain image; §4–§8 derive
     all of those.
   - **Where packages come from.** An upstream that ships its own flake is an input of the catalog flake, and
     the catalog flake re-exports its package, optionally overriding it. An upstream without a flake is a plain
     source input, and Nix expressions in the catalog directory package it. Either way the catalog's
     `flake.lock` pins every input, so the catalog has one Nix lock, not one per component.
   - **Platforms.** Each declared platform maps to a Nix system (`linux/amd64` → `x86_64-linux`, `linux/arm64`
     → `aarch64-linux`), and NVKR builds `packages.<system>.<attribute>`. Each architecture builds natively on
     a runner of that architecture; cross-compilation and emulated builders are not admitted. The
     `packages.<system>` name is only a convention, so NVKR also checks that the evaluated derivation's own
     `system` equals the declared platform's.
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

   For `nix` the pin is the **derivation path** of the component's package on each platform, recorded with the
   attribute and system it was evaluated from. Nix computes the derivation path from the complete recipe: the
   source of every input in `flake.lock`, every Nix expression involved, every dependency's own recipe, and the
   hash of every download. Any change to any of those gives a different path, and nothing else does, so the
   path alone is an exact identity and no separate hash of `flake.lock` is needed.
   - `catalog pin` evaluates each package and records its derivation path (ADR-22 §8).
   - Before building, NVKR evaluates again and stops if the result differs from the pin. That catches a
     `flake.lock` or Nix expression change that moves this component's derivation and was not re-pinned. A
     change that leaves the derivation path the same, such as a bump to an input only another component uses,
     does not change this component's build and is not reported for it.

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
   authenticated catalog snapshot (ADR-22 §8), as a `path:` flake with `pins.lock.yaml` left out, never against
   a network flake reference or a Git checkout, with
   `--print-out-paths`, `--no-update-lock-file` and the settings in §8. `--no-update-lock-file` makes a build
   fail when `flake.lock` is missing or does not cover an input, where Nix would otherwise resolve that input
   on the fly and build from an unpinned revision; updating the lock is always an explicit `nix flake lock` or
   `nix flake update` (ADR-22 §8). NVKR passes `--out-link` into the Run's workspace, not `--no-link`, so Nix
   holds a garbage-collection root on the output until the Run has observed and exported its closure. Artifact packaging and output selection remain an
   orthogonal axis and are not overloaded to carry builder type.

   **A `nix` artifact is always its output store path with its full runtime closure.** A Nix-built program
   references other store paths (its interpreter, libraries and scripts) and works only with them present, so
   NVKR never copies a file out of the store, and a `nix` component declaring `artifactPath` is a catalog
   error. The artifact is a **closure manifest**: for each store path in the output's runtime closure, its
   path, NAR hash and references, sorted and serialized through the canonical codec. The manifest names its
   **roots**: every output path Nix prints for the attribute. A package with several outputs has several roots,
   and Nix's own default selects them. Verification checks that the manifest's paths are exactly the transitive
   closure of those roots, with no path missing and none added. Its digest is the
   artifact identity, and because each NAR hash pins its path's bytes, it covers every store path the output
   references. Host dependencies resolved at run time, such as the kernel or `/etc`, are outside it. Within
   CI the store-path bytes travel in the pipeline's binary cache (§7); verification fetches each path and
   re-hashes it against the manifest.

   The closure-manifest digest is the only released identity; the output store path is a field inside the
   manifest. How released closures reach consumers outside CI is deferred to ADR-20; the CI cache is not a
   publication target. A consumer can also evaluate the catalog flake tree of the release, which pure
   evaluation resolves to the same store path. Because store paths are named by recipe, not by bytes, a
   consumer's own local build of that path is equal in bytes to the release only if the derivation reproduces
   (§9); the manifest's NAR hashes are what prove byte equality.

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
     warning. The Environment may also declare a key allowlist, which is enforced after the build: a consumed
     path signed only by keys outside it fails the Run (§9). A content-addressed path, such as a fixed-output
     source, is checked by Nix against its content hash and needs no signature, so it is recorded as verified
     by content hash and the allowlist does not apply to it.
   - In either mode the flake's `nixConfig` is ignored (`accept-flake-config = false`), so no input can add a
     cache.
   - An empty Environment substituter list stops new substitution. It does not force a build of everything:
     Nix reuses any input already in the local store, including one substituted under an earlier policy. The
     realized input closure (§9) records each reused path's origin and signer, so that earlier policy stays
     visible. Removing a cache is an Environment change; it does not
     change any flake, lock or Build identity, because derivation paths do not depend on where dependencies
     came from.
   - Dependencies may be substituted. The **declared output itself is never substituted**: NVKR first realizes
     the derivation's input closure with substitution allowed, then builds the target with
     `substitute = false`. Nix builds the target, or reuses it when the local store already holds it; NVKR does
     not force a rebuild. Observation records which happened and rejects a target that entered the store by
     substitution (§9). Independent construction of the target is shown by the second-environment rebuild in
     §9, not by any single Run.
   - Provenance records what substitution was used, not what was configured: the signer of every substituted
     path is observed (§9) and carried in production provenance (ADR-09). A substituter that served nothing to
     the build has no effect on it and is not recorded.
   - Store paths move between CI jobs through an ordinary Nix binary cache — a `file://`, object-store or CI
     cache signed by a key held as a CI secret — not a bespoke transport. The cache is internal to the
     pipeline: it lets later jobs and Runs reuse what is already built, and it is never published. A store path
     shared by many closures is stored in it once. The cache signature carries no trust of its own, because
     verification re-hashes every path against the attested closure manifest (§6).

8. **Build isolation.** A `nix` build requires the Nix sandbox to be active, in either admitted execution mode:
   - **Daemon mode** on a runner host: the multi-user daemon is part of the runner's trusted computing base, like
     the container daemon in ADR-07 §3. The runner's user must not be a `trusted-user`, because a trusted client
     can override sandbox, substituter and key settings per command. The build-side settings are the daemon's:
     an untrusted client can neither set nor read them, and the daemon has no operation that reports its
     configuration. Before any build NVKR establishes each setting in one of three ways:
     - **Queried:** the Nix version, and that the client is untrusted (`nix store info --json`).
     - **Probed:** a per-Run probe derivation carrying a nonce, so that no store or cache can already hold its
       output, must find no network and no host paths. That tests `sandbox`, `sandbox-fallback` and the sandbox
       path settings by their effect. An attempt to add an unsigned nonce path must be refused, which tests
       `require-sigs`. Each Environment-declared substituter must be accepted without the daemon's
       untrusted-substituter warning.
     - **Declared:** the trusted key set, `pre-build-hook`, `builders` and
       `experimental-features` can be neither read nor probed. The operator declares them in the builder
       profile. NVKR compares that declaration with `/etc/nix/nix.conf` and fails on any disagreement. The
       comparison catches drift on a host whose file matches the running daemon; it does not prove the match,
       because the daemon may have been started with other options or not restarted after an edit. An operator
       who needs every setting observed uses single-user mode.

     Evaluation runs in NVKR's own client process, so NVKR sets the evaluation settings itself in this mode too.
   - **Single-user mode** as root inside a CI runner container (for example a NixOS image, or an Ubuntu image
     with Nix installed). NVKR writes the complete configuration and never inherits the image's `nix.conf`,
     which in common images disables the sandbox. The sandbox is nested inside the runner container, so the
     container must be granted the privilege to create the sandbox's namespaces, which a default Docker or
     Kubernetes container does not have. The exact grant — capabilities, seccomp and AppArmor profiles, or
     privileged mode — is the mode's **container privilege set**.

   In both modes NVKR requires `sandbox = true`, `sandbox-fallback = false` (the default silently disables the
   sandbox when it cannot be created), empty `extra-sandbox-paths`, `allow-import-from-derivation = false`,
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

   NVKR also recommends settings that keep builds on the observed host and inside the sandbox: the default
   `sandbox-paths`, no `impure-derivations` or `recursive-nix` in `experimental-features`, and empty `builders`. Single-user mode
   writes them. In daemon mode they belong to the operator: a declared value that differs emits a warning and
   is recorded with the Run, and the build proceeds. `post-build-hook` is not restricted, because it runs after
   the output is registered and is the usual way a daemon uploads to its own cache. Remote builders are not
   supported yet but are not blocked: a Run on a daemon with `builders` configured records that, so its
   evidence shows the sandbox checks may not cover the machine that ran the build. Admitting remote builders
   later means observing that machine as part of the builder profile.

9. **Reproducibility: verify, don't trust.** Nix raises the probability of bit-identical output — the reason it
   fits hard-to-reproduce upstreams like Kubernetes — but does not guarantee it for every derivation. NVKR's
   guarantee stays **verification-based**: the same verify re-hash **and** the two-machine bake-off apply to `nix`
   components, compared by closure-manifest digest and output NAR hash. For `nix` the bake-off uses Nix's own
   check, as <https://reproducible.nixos.org/> does: the first environment builds the target and publishes its
   closure to the CI binary cache; the second, deliberately different environment fetches that output and runs
   `nix build --rebuild --keep-failed`, which builds the target again in its sandbox and fails if the bytes
   differ. `--rebuild` never accepts an existing path, so the second build is always a fresh construction, and it
   uses exactly the dependency paths the first output was built against, so a mismatch is a divergence in the
   target itself. On divergence the kept output is compared with diffoscope and the report feeds ADR-08 §3. The
   check covers the target derivation only; extending it to the build-time closure is part of the per-component
   goal below. The realized closure
   is observed with `nix path-info --json --recursive` (NAR hash, references, deriver, signatures and whether each
   path was built locally) and `nix derivation show --recursive` (the build-time closure and its fixed-output
   inputs). The runtime closure alone omits the build-time inputs, such as the compiler, so NVKR also records
   the **realized build-time input closure**: the store paths the target's build consumed, which are the target
   derivation's input sources and the output of each of its direct input derivations, with that output's
   runtime closure. Each is queried with `nix path-info --json` for its NAR hash, its origin and its signatures
   (ADR-09 §3). The origin is one of three: substituted, built locally, or a source that Nix copied into the
   store during evaluation, such as a patch file in the catalog flake. The record stops there: when a compiler is substituted, the
   inputs that once built that compiler are never realized in this store and are not part of it. ADR-08 §5 compares this record across environments. A target output that was substituted rather than built locally fails the Run; whether this Run built
   the target or reused it from the local store is recorded, not required. For a reused target the input record
   describes this Run's store, not the build that produced the target: a derivation path fixes the recipe, not
   the input bytes. The bake-off's rebuild is what ties a target to inputs that were hashed.
   The goal is that every Nix-built component reproduces bit-for-bit, in the sense tracked publicly for NixOS
   at <https://reproducible.nixos.org/>. That is reached component by component: a component whose target does
   not yet reproduce across the bake-off stays outside the qualified reproduction claim until it does, and its
   divergence is a defect to fix, not a tolerated variance.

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
      that installs node components. The consumer receives the closure manifest and its store paths as a
      signed local binary cache and installs them with Nix (§6); it never receives a file copied out of the
      store.

### Source lanes for v1 production

Each component has exactly one declared production source lane, separate from the qualified builder taxonomy:

| Lane | Contract |
|---|---|
| `hermetic-build` | Pinned source commit/tree and pinned toolchain (a container image digest, or for `nix` the derivation path); enforced build network denial (for `nix`, the Nix sandbox, with the checked network uses in ADR-09 §5) |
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
architecture/ABI acceptance, installation and full-content qualification remain separate; see the
[implementation and evidence boundary](reconciliation/adr-13.md).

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
independent full-payload disk consumption, strict inspection and qualification remain unproved; the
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
or authenticate repository origin. Full disk evidence additionally requires ADR-13's live inspection and
semantic reconciliation.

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
closure and reconciling read-only disk inspection establishes controlled production and composition; it does not
establish disk reproduction. The root remains pipeline-attested unless ADR-07/08/14 independently admit and
compare its exact qualified disk subject.

Secret-valued Packer inputs are not public variables and may not be transported in process arguments, environment
variables, manifests, logs or evidence. The plain-image direct contract needs no such input. A diagnostic
direct-Packer `luks2` producer may explicitly declare exactly one public `luks_passphrase: changeit` variable.
That documented placeholder is a public logical input included in Build identity, not a secret reference.
Omission, duplicate bindings and other values fail capability admission without echoing their contents.
The shared pipeline admission owner enforces this before source, runtime or output work. This route admits
raw artifact retention locally or in ADR-18's build-only native ARC workflow. Native ARC publication additionally
requires explicit `build-provenance-v1` evidence, with the producer's `luks2` declaration bound through the
QCOW2 wrapper and signed release metadata. Encrypted inspection, strict publication and qualified reproduction
remain closed; publication authenticates production and exact delivery bytes, not confidentiality.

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
publication route, including public-bootstrap FDE only in build-provenance mode. General hosted VM, qualified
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
output membership. ADR-13 separately requires traced materials and read-only final-disk inspection for the
strict evidence route. Its explicit `build-provenance-v1` mode binds live producer/material
evidence and records inspection as not performed. The intermediate `installed-packages-v1` package
inventory is implemented; maintained activation awaits refreshed appliances with observed vendor and
measured pins. FDE retains build provenance. Strict inspection is deferred hardening. Current implementation
and evidence remain in [reconciliation](reconciliation/README.md). Embedded-software correctness and runtime validation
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
- Substituted dependencies are trusted by signature. Until the Environment's substituter list is empty, the
  closure below each target rests on the declared cache keys (initially `cache.nixos.org`), and
  provenance says so.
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
- **No substituters; pre-realize the full closure in a separate fetch job.** Rejected — it rebuilds the whole
  bootstrap toolchain on every Run and requires a bespoke store transport. Substitution is an explicit
  Environment policy, the target is never substituted, and a binary cache is the transport (§7).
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
  the C library in every component's artifact, and duplicates what the signed binary cache already carries. The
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
  dependencies and the substituter policy.
- **ADR-18:** a Nix execution route needs its own explicit admission, including the container privileges the
  sandbox needs on native AMD64 and ARM64 runners; none exists yet.
- **ADR-20:** decide how released `nix` closures and their manifests reach consumers outside CI; the CI binary
  cache is not a publication target (§6–§7).
- **ADR-22:** the catalog flake lock and per-platform derivation-path pins (§8 there).
- **ADR-08:** the two-machine bake-off covers `nix` components.
- **SADD / design notes:** update *Design Alternatives* to reflect pluggable builders rather than a single chosen
  substrate.

## Acceptance evidence

Current module evidence in `pkg/nvkr/buildgraph/nix_test.go`, `pkg/nvkr/buildgraph/prebuilt_test.go`, and
`pkg/nvkr/pipeline/pull_test.go` is partial. The existing `nix` catalog and IR fields (`flake.ref`,
`flake.lockDigest`, `flake.image`, an authored `buildCommand`, a required `artifactPath`) and the
container-based dispatch predate §2–§8
and are superseded; they remain only until the root-flake model replaces them. Acceptance requires a sandboxed
execution of one real Nix component from a catalog flake on each admitted execution mode, with a target
never substituted (even when a configured cache already holds it), a re-evaluated derivation path equal to
its pin, a closure manifest whose paths are carried by a signed binary cache and re-verified by NAR hash, a
runner that cannot create the sandbox failing admission before any build, the daemon-mode probes failing
admission against a daemon with the sandbox off and against one with `require-sigs` off, and a matching
second-environment `nix build --rebuild` of the first environment's published output; plus a test proving that byte-preserving acquisition has no
profile while a deterministic repackaging step changes the build graph and binds its output to the measured
builder profile.
