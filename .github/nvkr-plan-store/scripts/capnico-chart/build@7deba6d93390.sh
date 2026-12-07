mkdir -p charts/stage
cp -R chart charts/stage/capi-provider-nico
sed 's/^version:.*/version: 0.0.45/; s/^appVersion:.*/appVersion: "v0.0.45"/' chart/Chart.yaml > charts/stage/capi-provider-nico/Chart.yaml
tar -czf charts/capi-provider-nico-0.0.45.tgz -C charts/stage capi-provider-nico
