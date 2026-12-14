# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import contextlib
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import check
import yaml


class DryRunCleanupTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        fixture = self.root / "testdata" / "chart"
        fixture.mkdir(parents=True)
        self.definition = fixture / "definition.yaml"
        self.definition.write_text("internalTools: []\noutputs: []\n")
        self.enterContext(patch.object(check, "__file__", str(fixture / "check.py")))
        self.enterContext(patch("sys.argv", ["check.py", "arm64", "--dry-run"]))

    def test_cleanup_failure_preserves_failed_child_status(self):
        for status in (0, 29):
            with self.subTest(status=status):
                stderr = io.StringIO()
                with (
                    patch.object(check.subprocess, "run") as run,
                    patch.object(check.shutil, "rmtree", side_effect=OSError("cleanup denied")) as remove,
                    contextlib.redirect_stderr(stderr),
                    self.assertRaises(SystemExit) as result,
                ):
                    run.return_value.returncode = status
                    check.main()
                command = run.call_args.args[0]
                selected = self.root / command[command.index("--definition") + 1]
                scratch = selected.parent
                self.assertTrue(scratch.name.startswith("provider-chart-"))
                self.assertTrue(selected.is_file())
                remove.assert_called_once_with(scratch)
                if status:
                    self.assertEqual(result.exception.code, status)
                    diagnostic = stderr.getvalue()
                else:
                    diagnostic = result.exception.code
                self.assertIn("cleanup denied", diagnostic)
                self.assertIn(str(scratch), diagnostic)

    def test_successful_dry_run_removes_scratch(self):
        with patch.object(check.subprocess, "run") as run:
            run.return_value.returncode = 0
            check.main()
        run.assert_called_once()
        self.assertEqual(run.call_args.args[0][:3], ["bin/nvkr", "run", "plan"])
        self.assertNotIn("--attempt", run.call_args.args[0])
        self.assertEqual(list((self.root / ".nvkr").iterdir()), [])

    def test_local_command_keeps_attempt_for_inspection(self):
        with patch("sys.argv", ["check.py", "arm64"]), patch.object(check.subprocess, "run") as run:
            run.return_value.returncode = 7
            with self.assertRaises(SystemExit) as failure:
                check.main()
        self.assertEqual(failure.exception.code, 7)
        command = run.call_args.args[0]
        selected = self.root / command[command.index("--definition") + 1]
        self.assertTrue(selected.is_file())
        self.assertEqual(command[:3], ["bin/nvkr", "run", "local"])
        self.assertEqual(command[-4:], ["--attempt", "check", "--attempts-root",
                                       str(selected.parent.relative_to(self.root) / "runs")])

    def test_invalid_definition_removes_scratch_before_child_runs(self):
        self.definition.write_text("[")
        with patch.object(check.subprocess, "run") as run, self.assertRaises(yaml.YAMLError):
            check.main()
        run.assert_not_called()
        self.assertEqual(list((self.root / ".nvkr").iterdir()), [])


class LocalChartTest(unittest.TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.package = self.root / "packages/provisioned-provider-chart"
        self.package.mkdir(parents=True)
        self.image_digest = "sha256:" + "1" * 64
        self.chart_digest = "sha256:" + "2" * 64
        observed = [
            {"name": "cluster-api-provider-provisioned", "digest": self.image_digest},
            {"name": "provisioned-provider-chart", "digest": self.chart_digest},
        ]
        (self.root / "lifecycle.json").write_text(json.dumps({"observed": observed}))

    def test_missing_package(self):
        self.package.rmdir()
        with self.assertRaisesRegex(SystemExit, "image-bound OCI package not found"):
            check.verify_bound_chart(self.root, self.root, "0.1.0")

    def test_packaged_digest(self):
        for digest in (self.image_digest, "", "sha256:" + "3" * 64):
            with self.subTest(digest=digest), patch.object(check.subprocess, "run") as export:
                def write_chart(command, *, cwd, check):
                    self.assertEqual(cwd, self.root)
                    self.assertTrue(check)
                    self.assertEqual(command[:-1], [
                        "bin/nvkr", "publish", "chart", "--layout", str(self.package),
                        "--manifest", self.chart_digest, "--name", "cluster-api-provider-provisioned",
                        "--version", "0.1.0", "--out",
                    ])
                    values = yaml.safe_dump({"manager": {"image": {"digest": digest}}}).encode()
                    member = tarfile.TarInfo("cluster-api-provider-provisioned/values.yaml")
                    member.size = len(values)
                    with tarfile.open(command[-1], "w:gz") as archive:
                        archive.addfile(member, io.BytesIO(values))

                export.side_effect = write_chart
                if digest == self.image_digest:
                    check.verify_bound_chart(self.root, self.root, "0.1.0")
                else:
                    with self.assertRaisesRegex(SystemExit, "expected manager.image.digest"):
                        check.verify_bound_chart(self.root, self.root, "0.1.0")
                export.assert_called_once()
