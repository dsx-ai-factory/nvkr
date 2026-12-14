target_arch={{.Arch}}
case "$target_arch" in amd64|arm64) ;; *) echo 'Unsupported Helm target architecture' >&2; exit 1 ;; esac
case "$(uname -m)" in
  x86_64) arch=amd64; digest=c306b46f719b0a4da32d0f78ee21bf90ce8d602f15b22ab753f0674d1670a7f3 ;;
  aarch64) arch=arm64; digest=564de2191b881e9f71b5606b25345821ea1682f06ab90499d3ab22b530176da1 ;;
  *) echo 'Unsupported Helm execution architecture' >&2; exit 1 ;;
esac
curl --fail --location --max-time 120 --output /tmp/helm.tar.gz "https://get.helm.sh/helm-v4.2.4-linux-$arch.tar.gz"
printf '%s  %s\n' "$digest" /tmp/helm.tar.gz | sha256sum -c -
tar --no-same-owner -xzf /tmp/helm.tar.gz -C /tmp "linux-$arch/helm"
mkdir -p .nvkr-tools
cp "/tmp/linux-$arch/helm" .nvkr-tools/helm
export HELM_REPOSITORY_CONFIG=/tmp/nktp-repositories.yaml
export HELM_REPOSITORY_CACHE=/tmp/nktp-cache
pins="$(sha256sum nktp/Chart.yaml nktp/Chart.lock)"
timeout --kill-after=10s 120s .nvkr-tools/helm repo add nktp-otel https://open-telemetry.github.io/opentelemetry-helm-charts
timeout --kill-after=10s 120s .nvkr-tools/helm repo add nktp-prometheus https://prometheus-community.github.io/helm-charts
timeout --kill-after=10s 120s .nvkr-tools/helm repo add nktp-metrics https://kubernetes-sigs.github.io/metrics-server/
timeout --kill-after=10s 120s .nvkr-tools/helm dependency build nktp --skip-refresh
printf '%s\n' "$pins" | sha256sum -c -
printf '%s\n' \
  'c2ca1185c01e6e7f53dd1b7d131f0c9b3fa50e003ed068b784563a1b5a3422a1  nktp/charts/metrics-server-3.14.0.tgz' \
  '43c04561c4e276ec8aa095a26accb900fe13c83fbead8da054098c39b4a8bbac  nktp/charts/opentelemetry-kube-stack-0.27.0.tgz' \
  'b5116657063fe1776a04dd6ec0922066cee3a2c6860cd575811400f146f706b1  nktp/charts/prometheus-blackbox-exporter-11.20.2.tgz' \
  '70fab291e00a34c58fd943bb075fecc2e2e73fa95db1bcbbe7cdfe008795354a  nktp/charts/prometheus-node-exporter-4.56.1.tgz' \
  > /tmp/nktp-dependency-checksums.txt
# Chart.lock is the pinned Helm-generated name/repository/version list.
awk '/^- name: / { name=$3 } /^  repository: / { repo=$2 } /^  version: / { if (repo !~ /^file:/) print "nktp/charts/" name "-" $2 ".tgz" }' nktp/Chart.lock | LC_ALL=C sort > /tmp/nktp-remote-archives.txt
awk '{ print $2 }' /tmp/nktp-dependency-checksums.txt | LC_ALL=C sort > /tmp/nktp-checked-archives.txt
cmp /tmp/nktp-remote-archives.txt /tmp/nktp-checked-archives.txt
awk '/^- name: / { name=$3 } /^  version: / { print "nktp/charts/" name "-" $2 ".tgz" }' nktp/Chart.lock | LC_ALL=C sort > /tmp/nktp-locked-archives.txt
printf '%s\n' nktp/charts/*.tgz | LC_ALL=C sort > /tmp/nktp-vendored-archives.txt
cmp /tmp/nktp-locked-archives.txt /tmp/nktp-vendored-archives.txt
sha256sum -c /tmp/nktp-dependency-checksums.txt
# Expose only verified subcharts to the post-vendor image patch.
for chart in metrics-server opentelemetry-kube-stack prometheus-node-exporter; do
  set -- nktp/charts/"$chart"-*.tgz
  test "$#" = 1
  tar --no-same-owner -xzf "$1" -C nktp/charts "$chart"
  mv "$1" "/tmp/nktp-$chart.tgz"
done
# Dependency resolution uses the utility host; packaging uses the target.
if [ "$target_arch" != "$arch" ]; then
  case "$target_arch" in
    amd64) digest=c306b46f719b0a4da32d0f78ee21bf90ce8d602f15b22ab753f0674d1670a7f3 ;;
    arm64) digest=564de2191b881e9f71b5606b25345821ea1682f06ab90499d3ab22b530176da1 ;;
  esac
  curl --fail --location --max-time 120 --output /tmp/helm-target.tar.gz "https://get.helm.sh/helm-v4.2.4-linux-$target_arch.tar.gz"
  printf '%s  %s\n' "$digest" /tmp/helm-target.tar.gz | sha256sum -c -
  tar --no-same-owner -xzf /tmp/helm-target.tar.gz -C /tmp "linux-$target_arch/helm"
  cp "/tmp/linux-$target_arch/helm" .nvkr-tools/helm
fi
