chart=controller/deploy/charts/postgresql
metadata=$(helm show chart "$chart")
if ! awk -v version='0.1.2' '
  /^name:/ { name = $2 }
  /^version:/ { actual = $2 }
  /^dependencies:/ { deps = 1 }
  END { exit !(name == "postgresql" && actual == version && !deps) }
' <<< "$metadata" || [[ -e $chart/Chart.lock || -e $chart/charts ]]; then
  echo "expected dependency-free postgresql 0.1.2 in $chart/Chart.yaml" >&2
  exit 1
fi
# A floating NVKE source must not silently change the image behind a seed binding.
digest=$(helm show values "$chart" --jsonpath '{.image.digest}')
if [[ $digest != sha256:06cad38a5d9f5d24b4d83d86def30795d5e4b757fedbf5281172b576dedcd941 ]]; then
  echo "seed PostgreSQL image differs from seed-postgresql-image" >&2
  exit 1
fi
helm package "$chart" --destination charts
