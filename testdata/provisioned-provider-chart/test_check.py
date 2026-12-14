# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import contextlib
import io
from pathlib import Path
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

    def test_invalid_definition_removes_scratch_before_child_runs(self):
        self.definition.write_text("[")
        with patch.object(check.subprocess, "run") as run, self.assertRaises(yaml.YAMLError):
            check.main()
        run.assert_not_called()
        self.assertEqual(list((self.root / ".nvkr").iterdir()), [])
