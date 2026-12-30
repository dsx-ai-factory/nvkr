case '{{.Arch}}' in
  amd64) suffix=x86_64; arg=X86_64 ;;
  arm64) suffix=aarch64; arg=AARCH64 ;;
  *) echo 'Unsupported NICo Core architecture' >&2; exit 1 ;;
esac
# All three stamps are required before any BuildKit work, unset or empty.
: "${NICO_VERSION:?missing NICo version stamp}" "${NICO_COMMIT:?missing NICo commit stamp}" "${NICO_DATE:?missing NICo date stamp}"
revision="$(printf '%.8s' "$NICO_COMMIT")"
# Both bases install the Kea packages at the version upstream records beside them.
kea="$(cat /src/dev/docker/kea.version)"
[ -n "$kea" ] || { echo 'NICo Core kea.version must name a Kea package version' >&2; exit 1; }
layouts="$(mktemp -d)"
for base in build runtime; do
  buildctl-daemonless.sh build --frontend dockerfile.v0 \
    --local context=/src/. --local dockerfile=/src/dev/docker \
    --opt "filename=Dockerfile.$base-container-$suffix" \
    --opt 'platform=linux/{{.Arch}}' \
    --opt "build-arg:KEA_VERSION=$kea" \
    --output "type=oci,dest=$layouts/$base,tar=false" \
    --metadata-file "$layouts/$base.json"
done
# Assignments, not inline substitutions, so set -e stops on a missing or ambiguous digest.
digest() {
  found="$(grep -o '"containerimage.digest": *"sha256:[0-9a-f]*"' "$layouts/$1.json" | grep -o 'sha256:[0-9a-f]*')" || found=
  [ "$(printf '%s\n' "$found" | grep -cx 'sha256:[0-9a-f]\{64\}')" = 1 ] && [ "$(printf '%s\n' "$found" | wc -l)" -eq 1 ] || {
    echo "NICo Core $1 base metadata must name exactly one sha256 image digest" >&2; exit 1; }
  printf '%s\n' "$found"
}
build_digest="$(digest build)"
runtime_digest="$(digest runtime)"
buildctl-daemonless.sh build --frontend dockerfile.v0 \
  --local context=/src/. --local dockerfile=/src/dev/docker \
  --opt "filename=Dockerfile.release-container-$suffix" \
  --opt 'platform=linux/{{.Arch}}' \
  --oci-layout "build=$layouts/build" --oci-layout "runtime=$layouts/runtime" \
  --opt "build-arg:CONTAINER_BUILD_$arg=nico-core-build" \
  --opt "context:nico-core-build=oci-layout://build@$build_digest" \
  --opt "build-arg:CONTAINER_RUNTIME_$arg=nico-core-runtime" \
  --opt "context:nico-core-runtime=oci-layout://runtime@$runtime_digest" \
  --opt "build-arg:VERSION=$NICO_VERSION" --opt "build-arg:CI_COMMIT_SHORT_SHA=$revision" \
  --opt "build-arg:CI_COMMIT_TIMESTAMP=$NICO_DATE" \
  --opt "build-arg:SOURCE_DATE_EPOCH=$SOURCE_DATE_EPOCH" \
  --output 'type=oci,dest=/src/bin/nico-core-{{.Arch}}.oci.tar,oci-mediatypes=true,rewrite-timestamp=true'
