#!/usr/bin/env python3
"""Exercise the protected hardware cluster identity guard."""

from __future__ import annotations

import os
from pathlib import Path
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
GUARD = ROOT / "hack" / "verify-hardware-cluster-identity.sh"

MOCK_KUBECTL = r'''#!/usr/bin/env python3
import os
import sys

args = sys.argv[1:]
if args[:2] == ["config", "current-context"]:
    print(os.environ.get("MOCK_CONTEXT", "trussium-hw-test"))
elif args[:3] == ["config", "view", "--minify"]:
    print(os.environ.get("MOCK_API_SERVER", "https://hardware.example.invalid"))
else:
    print("unexpected kubectl invocation: " + repr(args), file=sys.stderr)
    sys.exit(2)
'''


class HardwareClusterIdentityTests(unittest.TestCase):
    def run_guard(
        self,
        *,
        context: str = "trussium-hw-test",
        api_server: str = "https://hardware.example.invalid",
        expected_context: str = "trussium-hw-test",
        expected_api_server: str = "https://hardware.example.invalid",
    ) -> subprocess.CompletedProcess[str]:
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        temp_path = Path(temp.name)
        mock_path = temp_path / "kubectl"
        mock_path.write_text(MOCK_KUBECTL, encoding="utf-8")
        mock_path.chmod(0o755)
        env = os.environ.copy()
        env.update({
            "PATH": str(temp_path) + os.pathsep + env.get("PATH", ""),
            "EXPECTED_CONTEXT": expected_context,
            "EXPECTED_KUBE_API_SERVER": expected_api_server,
            "MOCK_CONTEXT": context,
            "MOCK_API_SERVER": api_server,
        })
        return subprocess.run(
            ["bash", str(GUARD)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )

    def test_accepts_exact_protected_context_and_api_server(self) -> None:
        result = self.run_guard()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("Verified dedicated hardware validation cluster identity", result.stdout)

    def test_rejects_context_mismatch(self) -> None:
        result = self.run_guard(context="trussium-hw-other")
        self.assertEqual(result.returncode, 2)
        self.assertIn("refusing Kubernetes context", result.stderr)

    def test_rejects_non_validation_context_even_if_allowlisted(self) -> None:
        result = self.run_guard(
            context="production", expected_context="production",
        )
        self.assertEqual(result.returncode, 2)
        self.assertIn("refusing Kubernetes context", result.stderr)

    def test_rejects_api_server_mismatch(self) -> None:
        result = self.run_guard(api_server="https://production.example.invalid")
        self.assertEqual(result.returncode, 2)
        self.assertIn("does not match the protected environment's expected server", result.stderr)

    def test_fails_closed_when_protected_server_is_missing(self) -> None:
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        temp_path = Path(temp.name)
        mock_path = temp_path / "kubectl"
        mock_path.write_text(MOCK_KUBECTL, encoding="utf-8")
        mock_path.chmod(0o755)
        env = os.environ.copy()
        env.update({
            "PATH": str(temp_path) + os.pathsep + env.get("PATH", ""),
            "EXPECTED_CONTEXT": "trussium-hw-test",
        })
        env.pop("EXPECTED_KUBE_API_SERVER", None)
        result = subprocess.run(
            ["bash", str(GUARD)], env=env, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False,
        )
        self.assertEqual(result.returncode, 2)
        self.assertIn("EXPECTED_KUBE_API_SERVER", result.stderr)


if __name__ == "__main__":
    unittest.main(verbosity=2)
