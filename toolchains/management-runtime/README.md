# Management runtime

The Run builds this scratch image from the pinned NVKR source tree before it runs
an AICR recipe, bundle, or fixed verification command. The catalog command's pinned
Go image supplies the compiler during construction. The resulting consumer runtime
contains only the static launcher. It is never published or pulled from a registry.

Select an internal tool with `format: oci`, a native `platform`, and this source
producer as its `result`. A pinned-tool consumer selects that internal tool by
`toolchainTool` instead of `toolchainImage`. AICR remains a separately pinned release
executable mounted read-only at execution time.

The source producer uses `builderType: buildkit-rootless`, the pinned BuildKit
construction image, `outputType: oci-image`, and an OCI archive output. With the
repository mounted at `/src`, its build command is:

```sh
buildctl-daemonless.sh build --frontend dockerfile.v0 \
  --local context=/src --local dockerfile=/src/toolchains/management-runtime \
  --opt platform=linux/{{.Arch}} \
  --opt build-arg:GOLANG_IMAGE=docker.io/library/golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 \
  --output type=oci,dest=/src/out/management-runtime.oci.tar,oci-mediatypes=true
```

Set `writeDir: out` and `artifactPath: out/management-runtime.oci.tar`. The Definition
must pin the source commit and tree through its catalog lock, and explicitly select
the internal producer. A runtime archive, image ID, or recorded result alone cannot
authorize execution.

The launcher sets umask 022 and replaces itself with the mounted executable, using
only the executor-supplied environment. NVKR supplies the read-only mounts, private
writable output, no-network container, and owned cancellation. Runtime production
and consumption must use the same native Linux architecture. The produced runtime
has no qualification claim.

See the [runtime execution evidence](https://github.com/dsx-ai-factory/nvkr/pull/651) for Docker image-store
and hosted execution coverage. A loaded image can remain in the daemon cache after
Run cleanup; closing the Run revokes its receipt. Cache
contents cannot authorize another Run. Cleanup does not delete daemon images that
other Runs might be using.

Ordinary source packaging producers may also select `toolchainTool` with
`builderType: oci-hermetic`, no vendoring command and offline execution. They need
a source-built runtime containing their declared tools. This minimal AICR runtime
contains neither shell nor tar and therefore cannot run chart packaging commands.

The factory packages completed source outputs in a separate operation. Direct
pipeline execution with inline packaging is unavailable for Run-built runtimes;
it is refused before acquisition or output work.
