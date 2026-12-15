# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run the maintained provisioned-provider chart producer on a native Linux host."""

import argparse
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile

import yaml


def observed_digest(observed, name, attempt):
    matches = [output.get("digest") for output in observed if output.get("name") == name]
    digest = matches[0] if len(matches) == 1 else None
    if not isinstance(digest, str) or not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
        raise SystemExit(f"{attempt}: expected one observed sha256 digest for {name}")
    return digest


def verify_bound_chart(root, attempt, version):
    package = attempt / "packages/provisioned-provider-chart"
    if not package.is_dir():
        raise SystemExit(f"{package}: image-bound OCI package not found")
    observed = json.loads((attempt / "lifecycle.json").read_text())["observed"]
    provider = "cluster-api-provider-provisioned"
    image_digest = observed_digest(observed, provider, attempt)
    chart_digest = observed_digest(observed, "provisioned-provider-chart", attempt)

    with tempfile.TemporaryDirectory(dir=attempt) as directory:
        archive = Path(directory) / "chart.tgz"
        subprocess.run([
            "bin/nvkr", "publish", "chart", "--layout", str(package),
            "--manifest", chart_digest, "--name", provider,
            "--version", version, "--out", str(archive),
        ], cwd=root, check=True)
        with tarfile.open(archive, "r:gz") as chart:
            try:
                member = chart.getmember(f"{provider}/values.yaml")
                if not member.isfile():
                    raise SystemExit(f"{package}: expected a regular {member.name} file")
                values = yaml.safe_load(chart.extractfile(member))
                bound = values["manager"]["image"]["digest"]
            except (KeyError, TypeError, yaml.YAMLError) as error:
                raise SystemExit(f"{package}: cannot read manager.image.digest from {provider}/values.yaml") from error
        if bound != image_digest:
            raise SystemExit(f"{package}: expected manager.image.digest {image_digest}, found {bound!r}")
    print(f"Verified image-bound OCI package {package}: manager.image.digest={image_digest}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("arch", choices=("amd64", "arm64"))
    parser.add_argument("--dry-run", action="store_true", help="compile the selection only")
    args = parser.parse_args()

    fixture = Path(__file__).resolve().parent
    root = fixture.parents[1]
    workspace = root / ".nvkr"
    workspace.mkdir(exist_ok=True)
    scratch = Path(tempfile.mkdtemp(prefix="provider-chart-", dir=workspace))
    try:
        definition = yaml.safe_load((fixture / "definition.yaml").read_text())
        for output in definition["internalTools"] + definition["outputs"]:
            output["platform"] = f"linux/{args.arch}"
        selected = scratch / "definition.yaml"
        selected.write_text(yaml.safe_dump(definition))
        environment = f"docs/examples/nvke-tutorial/environment-local-{args.arch}.yaml"
        command = [
            "bin/nvkr", "run", "plan" if args.dry_run else "local",
            "--definition", str(selected.relative_to(root)), "--environment", environment,
        ]
        if not args.dry_run:
            command.extend(["--attempt", "check", "--attempts-root", str(scratch.relative_to(root) / "runs")])
        status = subprocess.run(command, cwd=root).returncode
        if status:
            if not args.dry_run:
                print(f"Run workspace: {scratch}", file=sys.stderr)
            raise SystemExit(status if status > 0 else 128 - status)
    finally:
        if args.dry_run:
            failed = sys.exc_info()[0] is not None
            try:
                shutil.rmtree(scratch)
            except OSError as error:
                message = f"Could not clean up {scratch}: {error}"
                if not failed:
                    raise SystemExit(message) from error
                print(message, file=sys.stderr)
    if args.dry_run:
        return

    component = "cluster-api-provider-provisioned-chart"
    catalog = root / "inputs/catalogs/nvke"
    recipe = yaml.safe_load((catalog / "registry.yaml").read_text())["components"][component]
    pin = yaml.safe_load((catalog / "pins.lock.yaml").read_text())["pins"][recipe["source"]]
    expected = (recipe["sourceRecipe"]["commitVersion"], pin["commit"])
    output = scratch / "runs/check/provisioned-provider-chart/out" / component
    archives = sorted(output.glob("*.tgz"))
    if len(archives) != 1:
        names = ", ".join(path.name for path in archives) or "none"
        raise SystemExit(f"{output}: expected one .tgz chart archive, found {len(archives)} ({names})")
    archive = archives[0]
    with tarfile.open(archive, "r:gz") as chart:
        metadata = yaml.safe_load(chart.extractfile("cluster-api-provider-provisioned/Chart.yaml"))
    actual = (metadata["version"], metadata["appVersion"])
    if actual != expected:
        raise SystemExit(f"{archive}: expected version/appVersion {expected}, found {actual}")
    print(f"Verified source archive {archive}: version={actual[0]}, appVersion={actual[1]}")
    verify_bound_chart(root, scratch / "runs/check", expected[0])


if __name__ == "__main__":
    main()
