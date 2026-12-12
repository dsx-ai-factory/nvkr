# JUnit report fixtures

`nvke-site-dry-run.xml` is a real report, replayed by the `junit-xml/v1` interpreter tests. NVKE's site controller
e2e suite (`controller/test/e2e` at `b58de34d7542bbda8ec8449c60eac23d3e8946df`) wrote it, unedited, as its own
selected-specs report, in `golang@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5`
(Go 1.27.4, linux/arm64). The test command ran as an unprivileged user, offline, with its source mounted
read-only at `/src`, writing the report to `/reports`, as `container-command/v1` runs a suite. Dependencies were
downloaded beforehand with network. The command exited 0:

```sh
go test -v -timeout 60m . -args -ginkgo.dry-run '-ginkgo.label-filter=site-controller && !nico-dsx' \
  -ginkgo.fail-on-empty -ginkgo.no-color -e2e.junit-report=/reports/site.junit.xml -e2e.environment=forge \
  -e2e.site-stage=full -e2e.capabilities=arch=amd64 \
  -e2e.versions=controller=v0.0.0-test,cli=v0.0.0-test,capi-provisioned=v0.0.0-test,kube=1.36.0
```

Other Ginkgo report shapes are excerpted inline in [`interpret_junit_test.go`](../../interpret_junit_test.go).
