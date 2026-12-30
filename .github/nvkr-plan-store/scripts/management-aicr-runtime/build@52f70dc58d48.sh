buildctl-daemonless.sh build --frontend dockerfile.v0 \
  --local context=/src --local dockerfile=/src/toolchains/management-runtime \
  --opt 'platform=linux/{{.Arch}}' \
  --opt 'build-arg:GOLANG_IMAGE=docker.io/library/golang:1.27.5@sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4' \
  --output type=oci,dest=/src/out/management-runtime.oci.tar,oci-mediatypes=true
