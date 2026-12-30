# CAPNICo controller native build

`capnico-controller-amd64.yaml` selects one Linux AMD64 controller image from the
maintained catalog. It uses the same pinned CAPNICo source and BuildKit producer
as the management bundle. `capnico-build-amd64.yaml` admits the native Docker
build without publication or signing.

On a native Linux AMD64 host, build the repository CLI and run from its root:

```sh
bin/nvkr run local \
  --capture-inputs-root "$PWD" \
  --definition inputs/definitions/diagnostics/capnico-controller-amd64.yaml \
  --environment inputs/environments/capnico-build-amd64.yaml \
  --runner-source "$PWD" \
  --attempt capnico-amd64-001 --jobs 1 --ui plain
```

The existing `e2e-quick.yml` workflow also accepts `capnico_amd64=true` and
`expected_commit=<full reviewed NVKR commit>`. This manual mode skips the quick
machinery jobs, checks the selected commit and native host/daemon architecture,
and runs the command above on `ubuntu-24.04` with an attempt named
`capnico-amd64-<run-attempt>` under `$RUNNER_TEMP/capnico-amd64/.nvkr/runs`. It does
not install emulation. The workflow retains these results for 14 days:

- The controller OCI archive's exact-byte SHA-256.
- The Run record, captured compiler inputs and executor Plan.
- Producer results, source receipts, terminal observation and SBOM.
- Build logs, CLI result and host/commit descriptions, including available diagnostics on failure after admission.

On the runner, the archive is beneath
`.nvkr/runs/<attempt>/capnico-controller-amd64/out/capnico-controller/`;
the Run record is `.nvkr/runs/<attempt>/lifecycle.json`. The hosted job places its
attempt root under the runner's temporary directory and uploads an Actions
artifact named `capnico-amd64-<commit>-<run-id>-<run-attempt>`.
The archive and packaged OCI layout stay on the disposable runner and are not
uploaded. Retaining product bytes elsewhere requires a separately approved private
transport. The workflow streams build progress to the job log as well as retaining it.

A successful build establishes `unqualified-local-execution` for this one
output. It supplies neither a two-platform image index nor a management bundle.
Reusing these bytes in a separate management Run still requires an admitted
transport and evidence handoff; copying the archive does not authorize reuse.
