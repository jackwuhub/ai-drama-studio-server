"""Local contract checks; never connect to SSH or modify remote hosts."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).parent))
from deploy import load_config


class DeployConfigTests(unittest.TestCase):
    def setUp(self):
        self.cfg = {
            "ssh_host": "server.example.com",
            "ssh_user": "deploy",
            "ssh_port": 22,
            "linux_arch": "amd64",
            "deploy_dir": "/opt/ai-drama-studio",
            "service_name": "ai-drama-studio-api",
            "api_port": 8080,
        }

    def parse(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "deploy.json"
            path.write_text(json.dumps(self.cfg), encoding="utf-8")
            return load_config(path)

    def test_valid_configuration(self):
        self.assertEqual(self.parse(), self.cfg)

    def test_reject_unsafe_fields(self):
        cases = (
            ("ssh_host", "-oProxyCommand=bad"),
            ("ssh_user", "name;command"),
            ("ssh_port", True),
            ("linux_arch", "windows"),
            ("deploy_dir", "/opt/../../etc"),
            ("deploy_dir", "/home/deploy"),
            ("service_name", "api.service;command"),
            ("api_port", 0),
        )
        for key, value in cases:
            with self.subTest(key=key, value=value):
                self.cfg[key] = value
                with self.assertRaises(ValueError):
                    self.parse()
                self.setUp()

    def test_missing_configuration(self):
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaises(ValueError):
                load_config(Path(directory) / "deploy.json")


class ActivationTests(unittest.TestCase):
    def test_activation_and_rollback(self):
        script = Path(__file__).with_name("activate.sh").read_bytes()
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory) / "app"
            bin_dir = Path(directory) / "mock-bin"
            bin_dir.mkdir()
            for name, contents in {
                "sudo": "#!/bin/sh\nexit 0\n",
                "curl": "#!/bin/sh\nif test \"$HEALTH_OK\" = 1; then echo '{\"status\":\"ready\"}'; else exit 7; fi\n",
                "sleep": "#!/bin/sh\nexit 0\n",
                "mv": "#!/bin/sh\nif test \"$1\" = -Tf; then shift; fi\nexec python3 -c 'import os,sys; os.replace(sys.argv[1],sys.argv[2])' \"$@\"\n",
            }.items():
                cmd = bin_dir / name
                cmd.write_text(contents, encoding="utf-8")
                cmd.chmod(0o755)
            for release in ("r-old", "r-new"):
                folder = base / "releases" / release
                (folder / "web" / "admin").mkdir(parents=True)
                for name in ("api", "app.env", "web/index.html", "web/admin/index.html"):
                    (folder / name).write_text("test", encoding="utf-8")
            (base / "current").symlink_to("releases/r-old")

            def activate(health):
                env = dict(os.environ, PATH=str(bin_dir) + os.pathsep + os.environ["PATH"], HEALTH_OK="1" if health else "0")
                return subprocess.run(["bash", "-s", "--", str(base), "r-new", "ai-drama-studio-api", "8080", "deploy"],
                                      input=script, env=env, capture_output=True, check=False)

            failed = activate(False)
            self.assertNotEqual(failed.returncode, 0, failed.stderr.decode())
            self.assertEqual((base / "current").readlink(), Path("releases/r-old"))
            passed = activate(True)
            self.assertEqual(passed.returncode, 0, passed.stderr.decode())
            self.assertEqual((base / "current").readlink(), Path("releases/r-new"))


if __name__ == "__main__":
    unittest.main()
