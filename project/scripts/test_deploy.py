"""Local contract checks; never run Git, connect to SSH, or modify remote hosts."""

from datetime import datetime, timezone
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import Mock, patch

sys.path.insert(0, str(Path(__file__).parent))
from deploy import APP_ENV_FILE, build_package, build_release, load_config, load_nginx, load_release_env, main, package_version, record_release, release_to_server, ssh_command, validate_release_secrets, verify_publish_source
from release_inventory import inspect, main as inventory

HEAD = "0123456789abcdef0123456789abcdef01234567"
VERSION = f"r-20261220-212500-{HEAD[:12]}"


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

    def test_identity_file_shared_by_ssh_and_rsync(self):
        with tempfile.TemporaryDirectory() as directory:
            key = Path(directory) / "ecs identity"
            key.touch(mode=0o600)
            self.cfg["ssh_identity_file"] = str(key)
            command = ssh_command(self.parse())
            self.assertEqual(command[-4:], ["-o", "IdentitiesOnly=yes", "-i", str(key)])
            self.assertEqual(shlex.split(shlex.join(command)), command)
            key.chmod(0o644)
            with self.assertRaises(ValueError):
                self.parse()

    def test_null_identity_uses_default_ssh_config(self):
        self.cfg["ssh_identity_file"] = None
        self.assertNotIn("-i", ssh_command(self.parse()))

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


class ReleaseEnvTests(unittest.TestCase):
    def test_does_not_fall_back_to_legacy_file_or_public_host(self):
        with tempfile.TemporaryDirectory() as directory:
            config = Path(directory)
            (config / "app.production.env").touch(mode=0o600)
            with self.assertRaisesRegex(ValueError, r"缺少 config/app\.env"):
                load_release_env(config, 8080)
            env = config / APP_ENV_FILE
            env.touch(mode=0o600)
            env.write_text("HTTP_ADDR=127.0.0.1:8080\nDB_HOST=public.example.org\n", encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "DB_HOST_PRIVATE"):
                load_release_env(config, 8080)

    def test_renders_one_private_env_without_shipping_local_overrides(self):
        with tempfile.TemporaryDirectory() as directory:
            config = Path(directory)
            env = config / APP_ENV_FILE
            env.touch(mode=0o600)
            shared = "HTTP_ADDR=127.0.0.1:8080\nDB_PORT=5433\nDB_NAME=app\nDB_USER=deploy\nDB_PASSWORD='test@/?# $'\nDB_TLS_MODE=disable\n"
            content = shared + "DB_HOST=public.example.org\nDB_HOST_PRIVATE=private.example.org\nAICOST_TOKEN=local-only\nAICOST_BASE_URL=https://local.example.org\nAICOST_TEXT_TOKEN=retired\nAPP_AICOST_REPRICE_OPERATOR_ID=retired\n"
            env.write_text(content, encoding="utf-8")
            self.assertEqual(load_release_env(config, 8080), (("DB_HOST=private.example.org\n" + shared).encode(), "private.example.org", 5433))
            self.assertEqual(env.read_text(encoding="utf-8"), content)
            for extra in ("DATABASE_URL=postgres://other.example.org", "DB_HOST=override.example.org", "DB_PORT=5434"):
                with self.subTest(extra=extra):
                    env.write_text(content + extra + "\n", encoding="utf-8")
                    with self.assertRaises(ValueError):
                        load_release_env(config, 8080)

    def test_release_carries_current_aicost_settings_without_enabling_by_default(self):
        with tempfile.TemporaryDirectory() as directory:
            config = Path(directory)
            env = config / APP_ENV_FILE
            env.touch(mode=0o600)
            base = ("HTTP_ADDR=127.0.0.1:8080\nDB_HOST_PRIVATE=private.example.org\n"
                    "DB_NAME=app\nDB_USER=user\nDB_PASSWORD=test\n"
                    "XIAOXIAO_API_KEY=fixture-xiaoxiao\nAICOST_API_KEY=fixture-aicost\n"
                    "AICOST_QUOTA_PER_USD=500000\nAPP_AICOST_OLD_GROUP=retired\n")
            env.write_text(base, encoding="utf-8")
            rendered, _, _ = load_release_env(config, 8080)
            self.assertIn(b"AICOST_API_KEY=fixture-aicost\n", rendered)
            self.assertIn(b"XIAOXIAO_API_KEY=fixture-xiaoxiao\n", rendered)
            self.assertNotIn(b"APP_ENABLE_AICOST_RUNTIME=", rendered)
            self.assertNotIn(b"APP_AICOST_LEDGER_UNIT=", rendered)
            self.assertNotIn(b"AICOST_QUOTA_PER_USD=", rendered)
            self.assertNotIn(b"APP_AICOST_OLD_GROUP=", rendered)
            enabled = base + "APP_ENABLE_AICOST_RUNTIME=1\nAPP_AICOST_LEDGER_UNIT=nominal_cny\n"
            env.write_text(enabled, encoding="utf-8")
            rendered, _, _ = load_release_env(config, 8080)
            self.assertIn(b"APP_ENABLE_AICOST_RUNTIME=1\n", rendered)
            self.assertNotIn(b"APP_AICOST_LEDGER_UNIT=", rendered)
            self.assertEqual(env.read_text(encoding="utf-8"), enabled)

    def test_resource_origin_changes_only_in_release_copy(self):
        with tempfile.TemporaryDirectory() as directory:
            config = Path(directory)
            env = config / APP_ENV_FILE
            env.touch(mode=0o600)
            base = "HTTP_ADDR=127.0.0.1:8080\nDB_HOST_PRIVATE=private.example.org\nDB_NAME=app\nDB_USER=user\nDB_PASSWORD=test\n"
            for source, expected in (("https://api.yuchuangworks.com", "https://static.yuchuangworks.com"),
                                     ("https://custom.example.org", "https://custom.example.org")):
                content = base + "APP_TEMP_ASSET_ORIGIN=" + source + "\n"
                env.write_text(content, encoding="utf-8")
                rendered, _, _ = load_release_env(config, 8080)
                self.assertIn(("APP_TEMP_ASSET_ORIGIN=" + expected).encode(), rendered)
                self.assertEqual(env.read_text(encoding="utf-8"), content)


class PackageTests(unittest.TestCase):
    def test_website_redirects_apex_to_canonical_host(self):
        config = Path(__file__).resolve().parents[1] / "config"
        site = load_nginx(config, {"deploy_dir": "/srv/test", "api_port": 8081, "service_name": "test-api"}, "website")["website.conf"]
        self.assertIn("server_name yuchuangworks.com www.yuchuangworks.com;", site)
        self.assertIn("server_name yuchuangworks.com;", site)
        self.assertEqual(site.count("return 308 https://www.yuchuangworks.com$request_uri;"), 2)
        self.assertEqual(site.count("include /etc/nginx/ssl/yuchuangworks/tls.conf;"), 2)
        self.assertIn("server_name www.yuchuangworks.com;", site)

    def test_secret_validation_does_not_accept_placeholders(self):
        from base64 import b64encode
        auth = b"APP_AUTH_SECRET=" + b"a" * 32 + b"\n"
        key = b"APP_ACTIVATION_CODE_SECRET="
        validate_release_secrets(auth + key + b64encode(b"b" * 32))
        with self.assertRaisesRegex(ValueError, "APP_ACTIVATION_CODE_SECRET"):
            validate_release_secrets(auth + key + b"REPLACE_WITH_BASE64_OF_32_RANDOM_BYTES")
        with self.assertRaisesRegex(ValueError, "APP_AUTH_SECRET"):
            validate_release_secrets(b"APP_AUTH_SECRET=REPLACE_WITH_AT_LEAST_32_RANDOM_BYTES\n" + key + b64encode(b"b" * 32))

    def test_site_renders_three_https_hosts_with_shared_certificate_and_redirects(self):
        config = Path(__file__).resolve().parents[1] / "config"
        sites = load_nginx(config, {"deploy_dir": "/srv/test", "api_port": 8081, "service_name": "test-api"})
        self.assertEqual(list(sites), ["api.conf", "web.conf"])
        self.assertEqual(sites["api.conf"].count("listen 80;"), 2)
        self.assertIn("server_name api.yuchuangworks.com;", sites["api.conf"])
        self.assertEqual(sites["web.conf"].count("listen 80;"), 1)
        for label in ("console", "ops"):
            self.assertIn(f"server_name {label}.yuchuangworks.com;", sites["web.conf"])
        self.assertNotRegex(sites["web.conf"], r"server_name\s+(?:dev|admin)\.yuchuangworks\.com\b")
        nginx = "\n".join(sites.values())
        self.assertEqual(nginx.count("listen 443 ssl;"), 4)
        self.assertEqual(nginx.count("include /etc/nginx/ssl/yuchuangworks/tls.conf;"), 4)
        self.assertIn("server_name static.yuchuangworks.com;", sites["api.conf"])
        self.assertIn("return 308 https://api.yuchuangworks.com$request_uri;", sites["api.conf"])
        self.assertIn("return 308 https://$host$request_uri;", sites["web.conf"])
        self.assertIn("server 127.0.0.1:8081;", nginx)
        self.assertEqual(nginx.count("access_log /var/log/test-api/nginx/access.log"), 3)
        self.assertEqual(nginx.count("error_log /var/log/test-api/nginx/error.log"), 4)
        self.assertNotIn("ai_drama_http_preview_blocked", nginx)

    def test_sites_keep_default_read_timeout_and_standard_text_overrides(self):
        config = Path(__file__).resolve().parents[1] / "config"
        sites = load_nginx(config, {"deploy_dir": "/srv/test", "api_port": 8081, "service_name": "test-api"})
        self.assertEqual(sites["api.conf"].count("\n    proxy_read_timeout 600s;"), 2)
        self.assertEqual(sites["web.conf"].count("\n    proxy_read_timeout 600s;"), 2)
        self.assertEqual(sites["web.conf"].count("proxy_read_timeout"), 2)
        for location in ("= /v1/chat/completions", "= /v1/messages", "= /v1/responses",
                         "~ ^/v1beta/models/[^/]+:(generateContent|streamGenerateContent)$"):
            self.assertIn(f"location {location} {{ proxy_read_timeout 24h;", sites["api.conf"])
        self.assertEqual(sites["api.conf"].count("proxy_read_timeout"), 6)

    def test_sites_share_request_body_limit_with_client_upload_exception(self):
        config = Path(__file__).resolve().parents[1] / "config"
        sites = load_nginx(config, {"deploy_dir": "/srv/test", "api_port": 8081, "service_name": "test-api"})
        for filename, hosts in (("api.conf", ("api",)), ("web.conf", ("console", "ops"))):
            for host in hosts:
                self.assertIn(f"server_name {host}.yuchuangworks.com;\n    client_max_body_size 100m;", sites[filename])
            self.assertEqual(sites[filename].count("client_max_body_size"), len(hosts) + (filename == "web.conf"))
        self.assertIn("location = /api/v1/admin/client-releases {\n        client_max_body_size 513m;",
                      sites["web.conf"])

    def test_temporary_asset_reads_use_only_the_api_gateway(self):
        config = Path(__file__).resolve().parents[1] / "config"
        sites = load_nginx(config, {"deploy_dir": "/srv/test", "api_port": 8081, "service_name": "test-api"})
        self.assertIn("location ^~ /api/v1/temporary-assets/ {\n"
                      "        access_log off;\n"
                      "        limit_except GET { deny all; }\n"
                      "        proxy_pass http://ai_drama_studio_api;\n"
                      "    }", sites["api.conf"])
        self.assertEqual(sites["web.conf"].count("location ^~ /api/v1/temporary-assets/ { access_log off; return 404; }"), 2)

    def test_resource_host_only_proxies_readable_resources(self):
        config = Path(__file__).resolve().parents[1] / "config"
        api = load_nginx(config, {"deploy_dir": "/srv/test", "api_port": 8081, "service_name": "test-api"})["api.conf"]
        static = api.split("server_name static.yuchuangworks.com;", 2)[2].split("server_name api.yuchuangworks.com;", 1)[0]
        self.assertIn("access_log off;", static)
        for path in ("/api/v1/temporary-assets/", "/api/v1/generated-images/", "/api/v1/public/client-releases/"):
            self.assertIn(path, static)
        self.assertEqual(static.count("limit_except GET { deny all; }"), 3)
        self.assertIn("location / { return 404; }", static)

    def test_sites_separate_web_entries_from_the_public_gateway(self):
        config = Path(__file__).resolve().parents[1] / "config"
        sites = load_nginx(config, {"deploy_dir": "/srv/test", "api_port": 8081, "service_name": "test-api"})
        user, admin = sites["web.conf"].split("server_name ops.yuchuangworks.com;")
        self.assertIn("server_name console.yuchuangworks.com;", user)
        self.assertIn("location ^~ /admin/ { return 404; }", user)
        self.assertIn("location = / { try_files /admin/index.html =404; }", admin)
        self.assertIn("location = /admin { return 404; }", admin)
        self.assertIn("location ^~ /admin/ { return 404; }", admin)
        self.assertIn("location = /index.html { return 404; }", admin)
        for web in (user, admin):
            self.assertIn("location /api/ { proxy_pass http://ai_drama_studio_api; }", web)
            for prefix in ("/v1/", "/v1beta/"):
                self.assertIn(f"location ^~ {prefix} {{ return 404; }}", web)
            self.assertNotIn("location = /v1/videos", web)
        self.assertIn("location ~ ^/(api|v1|v1beta)/ { proxy_pass http://ai_drama_studio_api; }", sites["api.conf"])
        self.assertIn("location ^~ /api/v1/admin/ { return 404; }", sites["api.conf"])

    def test_release_build_does_not_run_tests_or_vet(self):
        with patch("deploy.go_tool", return_value="go"), patch("deploy.web_tools", return_value=(["pnpm"], {})), patch("deploy.run") as run:
            build_release({"linux_arch": "amd64"}, Path("/private/stage"))
        self.assertEqual([call.args[0][:2] if call.args[0][0] == "go" else call.args[0][:4]
                          for call in run.call_args_list],
                         [["go", "build"], ["pnpm", "--dir", "web", "install"], ["pnpm", "--dir", "web", "build"]])
        self.assertEqual(run.call_args.kwargs["env"]["VITE_API_BASE_URL"], "")

    def test_partial_release_only_uses_its_own_build_tool(self):
        for scope, tool in (("api", "go"), ("web", "pnpm")):
            with self.subTest(scope=scope), patch("deploy.go_tool", return_value="go") as go, \
                    patch("deploy.web_tools", return_value=(["pnpm"], {})) as web, patch("deploy.run") as run:
                build_release({"linux_arch": "amd64"}, Path("/private/stage"), scope)
                (web if scope == "api" else go).assert_not_called()
                self.assertEqual({call.args[0][0] for call in run.call_args_list}, {tool})

    def test_archive_contains_only_release_inputs_and_is_private(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            config = root / "config"
            config.mkdir()
            for name in (APP_ENV_FILE, "deploy.json", "app.production.env"):
                (config / name).write_text("must not leak", encoding="utf-8")
            (config / "api.conf").write_text("server 127.0.0.1:__API_PORT__;", encoding="utf-8")
            (config / "web.conf").write_text("root __DEPLOY_DIR__/current/web;", encoding="utf-8")
            cfg = {"deploy_dir": "/srv/service", "api_port": 8081, "service_name": "test-api"}
            nginx = load_nginx(config, cfg)

            def build(_cfg, stage, scope, *, offline):
                if scope != "web":
                    (stage / "api").touch(mode=0o755)
                if scope != "api":
                    (stage / "web").mkdir()
                    (stage / "web/index.html").touch()

            with patch("deploy.ROOT", root), patch("deploy.build_release", side_effect=build):
                archive = build_package(cfg, "r-test", b"test production", nginx)
                for scope, members in (("web", {"web", "web/index.html", "web.conf"}), ("api", {"api", APP_ENV_FILE, "api.conf"})):
                    partial = build_package(cfg, f"r-{scope}", None if scope == "web" else b"test production", load_nginx(config, cfg, scope), scope)
                    with tarfile.open(partial) as bundle:
                        self.assertEqual(set(bundle.getnames()), members)
            self.assertEqual(archive.stat().st_mode & 0o777, 0o600)
            with tarfile.open(archive) as bundle:
                self.assertEqual(set(bundle.getnames()), {"api", "web", "web/index.html", "api.conf", "web.conf", APP_ENV_FILE})
                self.assertEqual(bundle.getmember(APP_ENV_FILE).mode, 0o600)
                self.assertEqual(bundle.extractfile(APP_ENV_FILE).read(), b"test production")
                self.assertEqual(bundle.extractfile("api.conf").read(), b"server 127.0.0.1:8081;")
                self.assertEqual(bundle.extractfile("web.conf").read(), b"root /srv/service/current/web;")

    def test_package_is_offline_and_deploy_preflights_before_build(self):
        cfg = {
            "ssh_user": "deploy", "ssh_host": "test.example.org", "ssh_port": 22,
            "deploy_dir": "/srv/test", "linux_arch": "amd64", "service_name": "test", "api_port": 8080,
        }
        for action in ("package", "deploy"):
            argv = ["deploy.py", action] + (["--version", VERSION, "--notes", "测试功能"] if action == "deploy" else [])
            with self.subTest(action=action), patch.object(sys, "argv", argv), \
                    patch("deploy.load_config", return_value=cfg), patch("deploy.load_release_env", return_value=(b"env", "db.internal", 5432)), \
                    patch("deploy.validate_release_secrets"), patch("deploy.load_nginx", return_value={}), patch("deploy.build_package", return_value=Path("package.tar.gz")) as build, \
                    patch("deploy.git_head", return_value=HEAD), patch("deploy.verify_publish_source", return_value=HEAD) as verify, \
                    patch("deploy.run_remote_script", side_effect=ValueError("preflight failed")) as preflight, \
                    patch("deploy.release_to_server") as push:
                if action == "package":
                    main()
                    build.assert_called_once()
                    self.assertTrue(build.call_args.kwargs["offline"])
                    verify.assert_not_called()
                    preflight.assert_not_called()
                else:
                    with self.assertRaisesRegex(ValueError, "preflight failed"):
                        main()
                    verify.assert_called_once_with(VERSION)
                    build.assert_not_called()
                    preflight.assert_called_once()
                push.assert_not_called()

    def test_deploy_streams_the_archive_then_activates(self):
        cfg = {"deploy_dir": "/srv/drama", "service_name": "drama", "api_port": 8080, "ssh_user": "deploy"}
        ssh = ["ssh", "--", "deploy@test.example.org"]
        events = []

        def upload(command, *, stdin):
            self.assertEqual(command[:-1], ssh)
            self.assertIn("/srv/drama/releases/r-test", shlex.split(command[-1]))
            self.assertEqual(stdin.read(), b"archive bytes")
            events.append("upload")

        def activate(transport, script, *args):
            self.assertEqual((transport, script), (ssh, "activate.sh"))
            self.assertEqual(args, ("/srv/drama", "r-test", "drama", "8080", "deploy", "all"))
            events.append("activate")

        with tempfile.TemporaryDirectory() as directory:
            archive = Path(directory) / "release.tar.gz"
            archive.write_bytes(b"archive bytes")
            with patch("deploy.run", side_effect=upload), patch("deploy.run_remote_script", side_effect=activate):
                release_to_server(ssh, cfg, "r-test", archive)
        self.assertEqual(events, ["upload", "activate"])

    def test_offline_build_disables_dependency_network(self):
        with patch("deploy.go_tool", return_value="go"), patch("deploy.web_tools", return_value=(["pnpm"], {})), patch("deploy.run") as run:
            build_release({"linux_arch": "amd64"}, Path("/private/stage"), offline=True)
        self.assertEqual(run.call_args_list[0].kwargs["env"]["GOPROXY"], "off")
        self.assertEqual(run.call_args_list[0].kwargs["env"]["GOTOOLCHAIN"], "local")
        self.assertIn("--offline", run.call_args_list[1].args[0])

    def test_deploy_go_cache_is_private_and_removed_only_after_activation(self):
        cfg = {"ssh_user": "deploy", "ssh_host": "test.example.org", "ssh_port": 22,
               "deploy_dir": "/srv/test", "linux_arch": "amd64", "service_name": "test", "api_port": 8080}
        for failure in (None, "build", "activation"):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as directory:
                caches = []

                def build(*args, **kwargs):
                    cache = kwargs["go_cache"]
                    caches.append(cache)
                    (cache / "compiled").write_text("cache", encoding="utf-8")
                    if failure == "build":
                        raise ValueError("build failed")
                    return Path("release.tar.gz")

                def activate(*args):
                    if failure == "activation":
                        raise ValueError("activation failed")

                with patch("deploy.ROOT", Path(directory)), patch.object(sys, "argv", ["deploy.py", "deploy-api", "--version", VERSION, "--notes", "测试功能"]), \
                        patch.multiple("deploy", load_config=Mock(return_value=cfg),
                                       load_release_env=Mock(return_value=(b"env", "db.internal", 5432)),
                                       validate_release_secrets=Mock(), load_nginx=Mock(return_value={}),
                                       verify_publish_source=Mock(return_value=HEAD), run_remote_script=Mock(),
                                       build_package=Mock(side_effect=build), require_clean_head=Mock(),
                                       release_to_server=Mock(side_effect=activate), record_release=Mock(),
                                       release_inventory=Mock()):
                    if failure:
                        with self.assertRaisesRegex(ValueError, "failed"):
                            main()
                    else:
                        main()
                self.assertEqual(len(caches), 1)
                self.assertEqual(caches[0].exists(), failure is not None)

    def test_go_build_uses_explicit_deploy_cache(self):
        with patch("deploy.go_tool", return_value="go"), patch("deploy.run") as run:
            build_release({"linux_arch": "amd64"}, Path("/private/stage"), "api",
                          go_cache=Path("/private/deploy-cache"))
        self.assertEqual(run.call_args.kwargs["env"]["GOCACHE"], "/private/deploy-cache")


class GitReleaseTests(unittest.TestCase):
    tag = f"refs/tags/{VERSION}"
    branch_ref = f"{HEAD}\trefs/heads/main\n"
    tag_ref = f"{HEAD}\t{tag}\n"

    def test_offline_package_names_use_beijing_or_legacy_fallback(self):
        utc = datetime(2026, 12, 19, 16, 1, 2, tzinfo=timezone.utc)
        with patch("deploy.git_head", return_value=HEAD), patch("deploy.datetime", wraps=datetime) as clock:
            clock.now.side_effect = utc.astimezone
            self.assertEqual(package_version(), f"r-20261220-000102-{HEAD[:12]}")
        with patch("deploy.git_head", side_effect=FileNotFoundError):
            self.assertRegex(package_version(), r"^r-[0-9a-f]{32}$")

    def test_accepts_both_lightweight_and_annotated_pushed_tags(self):
        for remote_tag in (self.tag_ref, f"{'a' * 40}\t{self.tag}\n{HEAD}\t{self.tag}^{{}}\n"):
            with self.subTest(tag=remote_tag), patch("deploy.git_output", side_effect=[HEAD, HEAD, "", HEAD, self.branch_ref + remote_tag]) as git:
                self.assertEqual(verify_publish_source(VERSION), HEAD)
                git.assert_called_with("ls-remote", "origin", "refs/heads/main", self.tag, f"{self.tag}^{{}}")

    def test_publish_rejects_untagged_unpushed_or_dirty_sources(self):
        other = "f" * 40
        scenarios = (
            ([HEAD, HEAD, " M project/main.go\n"], "Git 工作区干净"),
            ([HEAD, other], "HEAD 不变"),
            ([HEAD, HEAD, "", subprocess.CalledProcessError(1, "git")], "缺少指向 HEAD 的本地"),
            ([HEAD, HEAD, "", other], "本地 Git tag 未指向 HEAD"),
            ([HEAD, HEAD, "", HEAD, subprocess.CalledProcessError(1, "git")], "无法查询 origin"),
            ([HEAD, HEAD, "", HEAD, f"{other}\trefs/heads/main\n" + self.tag_ref], "origin/main 的最新提交"),
            ([HEAD, HEAD, "", HEAD, self.branch_ref], "远端 origin 缺少"),
            ([HEAD, HEAD, "", HEAD, self.branch_ref + f"{other}\t{self.tag}\n"], "远端 origin 缺少"),
        )
        for outputs, message in scenarios:
            with self.subTest(message=message), patch("deploy.git_output", side_effect=outputs):
                with self.assertRaisesRegex(ValueError, message):
                    verify_publish_source(VERSION)

    def test_invalid_version_rejected_before_contacting_origin(self):
        with patch("deploy.git_output", return_value=HEAD) as git:
            with self.assertRaisesRegex(ValueError, "日期或时分秒无效"):
                verify_publish_source(f"r-20260230-212500-{HEAD[:12]}")
            git.assert_not_called()
            with self.assertRaisesRegex(ValueError, "短提交必须与当前 HEAD"):
                verify_publish_source("r-20261220-212500-ffffffffffff")
            git.assert_called_once_with("rev-parse", "--verify", "HEAD^{commit}")

    def test_release_ledger_records_full_commit(self):
        with patch("deploy.run") as run:
            record_release(["ssh", "--", "deploy@host"], {"deploy_dir": "/srv/test"}, VERSION, "web", "上线网页", HEAD)
        entry = json.loads(run.call_args.kwargs["input"])
        self.assertEqual((entry["version"], entry["git_commit"], entry["scope"], entry["notes"]), (VERSION, HEAD, "web", "上线网页"))

    def test_all_publish_actions_require_explicit_version(self):
        for action in ([], ["deploy"], ["deploy-web"], ["deploy-api"]):
            with self.subTest(action=action), patch.object(sys, "argv", ["deploy.py", *action]), \
                    patch("deploy.load_config") as config, patch("sys.stderr"):
                with self.assertRaises(SystemExit) as exc:
                    main()
                self.assertEqual(exc.exception.code, 2)
                config.assert_not_called()

    def test_deploy_checks_git_before_preflight_and_checks_local_state_before_upload(self):
        cfg = {"ssh_user": "deploy", "ssh_host": "test.example.org", "ssh_port": 22,
               "deploy_dir": "/srv/test", "linux_arch": "amd64", "service_name": "test", "api_port": 8080}
        archive = Path("test.tar.gz")
        for stale_source in (True, False):
            events = Mock()
            events.verify.return_value = HEAD
            events.build.return_value = archive
            events.clean.side_effect = ValueError("changed during build") if stale_source else None
            with self.subTest(stale_source=stale_source), patch.object(sys, "argv", ["deploy.py", "deploy-web", "--version", VERSION, "--notes", "上线网页"]), \
                    patch("deploy.load_config", return_value=cfg), patch("deploy.load_nginx", return_value={}), \
                    patch.multiple("deploy", verify_publish_source=events.verify, run_remote_script=events.preflight,
                                   build_package=events.build, require_clean_head=events.clean, release_to_server=events.upload,
                                   record_release=events.record, release_inventory=events.prune):
                if stale_source:
                    with self.assertRaisesRegex(ValueError, "changed during build"):
                        main()
                else:
                    main()
                    self.assertEqual(events.record.call_args.args[2:], (VERSION, "web", "上线网页", HEAD))
                expected = ["verify", "preflight", "build", "clean"]
                if not stale_source:
                    expected += ["upload", "record", "prune"]
                self.assertEqual([call[0] for call in events.mock_calls], expected)


class InventoryTests(unittest.TestCase):
    def test_prune_preserves_current_five_history_and_transitive_dependencies(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            names = [f"r-{i:032x}" for i in range(10)]
            names[0], names[8] = VERSION, f"r-20261219-212500-{HEAD[:12]}"
            releases = base / "releases"
            for i, name in enumerate(names):
                folder = releases / name
                (folder / "web/admin").mkdir(parents=True)
                for artifact in ("api", "api.conf", "app.env", "web.conf", "web/index.html", "web/admin/index.html"):
                    (folder / artifact).write_text("test")
                os.utime(folder, (1000 + i, 1000 + i))
            (base / "current").symlink_to(Path("releases", names[0]))
            for source, target in ((names[8], names[3]), (names[3], names[2])):
                path = releases / source / "api"
                path.unlink()
                path.symlink_to(f"../{target}/api")
            (releases / names[9] / ".pending").touch()
            for i, name in enumerate(names):
                os.utime(releases / name, (1000 + i, 1000 + i))
            assets = base / "assets"
            assets.mkdir()
            (assets / names[1]).write_text("not a release")
            (releases / "r-foreign").symlink_to(assets)
            _, _, _, keep, dependencies, _, _ = inspect(base)
            self.assertEqual(keep, {names[0], *names[4:9]})
            self.assertEqual(dependencies, set(names[2:4]))
            with patch("builtins.print"):
                inventory(base, "prune-plan")
                self.assertTrue((releases / names[1]).exists())
                self.assertFalse((base / ".activate.lock").exists())
                inventory(base, "prune")
            self.assertFalse((releases / names[1]).exists())
            self.assertTrue(all((releases / name).is_dir() for name in keep | dependencies | {names[9]}))
            self.assertEqual((assets / names[1]).read_text(), "not a release")


class ActivationTests(unittest.TestCase):
    def test_activation_and_rollback(self):
        script = Path(__file__).with_name("activate.sh").read_bytes()
        old = "r-" + "1" * 32
        labels = ("bad-nginx", "bad-health", "new", "first", "legacy-web", "web", "web-fail", "api", "api-fail")
        versions = {label: f"r-20261220-2125{i:02d}-{HEAD[:12]}" for i, label in enumerate(labels)}
        versions["old"] = old
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory) / "app"
            bin_dir = Path(directory) / "mock-bin"
            bin_dir.mkdir()
            for name, contents in {
                "sudo": "#!/bin/sh\nprintf '%s\\n' \"$*\" >> calls\nif test \"$2 $3\" = 'nginx -t' && test -L current; then ! grep -qx invalid current/api.conf current/web.conf; else exit 0; fi\n",
                "curl": "#!/bin/sh\ncase \"$*\" in */readyz) test \"$HEALTH_OK\" = 1 && echo '{\"status\":\"ready\"}';; */v1/models) printf 401;; *) if test \"$WEB_OK\" = 1; then printf 200; else printf 500; fi;; esac\n",
                "readlink": "#!/bin/sh\nif test \"$1\" = -e; then shift 2; exec python3 -c 'from pathlib import Path; import sys; print(Path(sys.argv[1]).resolve(strict=True))' \"$1\"; fi\nexec /usr/bin/readlink \"$@\"\n",
                "sleep": "#!/bin/sh\nexit 0\n",
                "flock": "#!/bin/sh\nexit 0\n",
                "mv": "#!/bin/sh\nif test \"$1\" = -Tf; then shift; fi\nexec python3 -c 'import os,sys; os.replace(sys.argv[1],sys.argv[2])' \"$@\"\n",
            }.items():
                cmd = bin_dir / name
                cmd.write_text(contents, encoding="utf-8")
                cmd.chmod(0o755)
            def folder_for(label):
                return base / "releases" / versions[label]

            def assert_current(label):
                self.assertEqual((base / "current").readlink(), Path("releases", versions[label]))

            for release in ("old", "bad-nginx", "bad-health", "new", "first"):
                folder = folder_for(release)
                (folder / "web" / "admin").mkdir(parents=True)
                for name in ("api", APP_ENV_FILE, "api.conf", "web.conf", "web/index.html", "web/admin/index.html"):
                    if release == "old" and name == APP_ENV_FILE:
                        (folder / "app.production.env").write_text("test legacy", encoding="utf-8")
                        (folder / APP_ENV_FILE).symlink_to("app.production.env")
                        continue
                    (folder / name).write_text("test", encoding="utf-8")
                (folder / "api.conf").write_text(f"api for {release}\n", encoding="utf-8")
                (folder / "web.conf").write_text("invalid\n" if release == "bad-nginx" else f"web for {release}\n", encoding="utf-8")
            (base / "current").symlink_to(Path("releases", old))

            def activate(release, health, scope="all", web_ok=True):
                env = dict(os.environ, PATH=str(bin_dir) + os.pathsep + os.environ["PATH"], HEALTH_OK="1" if health else "0", WEB_OK="1" if web_ok else "0")
                return subprocess.run(["bash", "-s", "--", str(base), versions.get(release, release), "ai-drama-studio-api", "8080", "deploy", scope],
                                      input=script, env=env, capture_output=True, check=False)

            self.assertEqual(activate("old", True).returncode, 2)
            self.assertEqual(activate("r-foreign", True, "rollback").returncode, 2)
            legacy_web = folder_for("legacy-web")
            (legacy_web / "web/admin").mkdir(parents=True)
            for name in ("web.conf", "web/index.html", "web/admin/index.html"):
                (legacy_web / name).write_text("test", encoding="utf-8")
            web = activate("legacy-web", False, "web")
            self.assertEqual(web.returncode, 0, web.stderr.decode())
            self.assertEqual((legacy_web / APP_ENV_FILE).resolve(), (folder_for("old") / "app.production.env").resolve())
            (base / "current").unlink()
            (base / "current").symlink_to(Path("releases", old))

            for release, health in (("bad-nginx", True), ("bad-health", False)):
                failed = activate(release, health)
                self.assertNotEqual(failed.returncode, 0, failed.stderr.decode())
                assert_current("old")
                self.assertEqual((base / "current/api.conf").read_text(), "api for old\n")
                self.assertEqual((base / "current/web.conf").read_text(), "web for old\n")
            passed = activate("new", True)
            self.assertEqual(passed.returncode, 0, passed.stderr.decode())
            assert_current("new")
            calls = (base / "calls").read_text().splitlines()
            create_log = "-n install -d -o deploy -m 0700 -- /var/log/ai-drama-studio-api/api"
            unit_path = "/etc/systemd/system/ai-drama-studio-api.service"
            self.assertIn(create_log, calls)
            self.assertLess(calls.index(create_log), next(i for i, call in enumerate(calls) if call.startswith("-n install -m 0644 ") and call.endswith(unit_path)))
            self.assertGreaterEqual(sum(call.startswith("-n install -m 0644 ") and call.endswith(unit_path) for call in calls), 5)
            self.assertFalse((base / "current/app.env").is_symlink())
            self.assertFalse((base / "current/app.production.env").exists())
            self.assertEqual((base / "current/app.env").stat().st_mode & 0o777, 0o600)
            for release in ("web", "web-fail"):
                folder = folder_for(release)
                (folder / "web/admin").mkdir(parents=True)
                for name in ("web.conf", "web/index.html", "web/admin/index.html"):
                    (folder / name).write_text(release, encoding="utf-8")
            (base / "calls").write_text("")
            self.assertNotEqual(activate("web-fail", False, "web", False).returncode, 0)
            assert_current("new")
            web = activate("web", False, "web")
            self.assertEqual(web.returncode, 0, web.stderr.decode())
            self.assertNotIn("ai-drama-studio-api.service", (base / "calls").read_text())
            self.assertEqual((base / "current/api").resolve(), (folder_for("new") / "api").resolve())
            for release in ("api", "api-fail"):
                folder = folder_for(release)
                folder.mkdir()
                for name in ("api", "api.conf", APP_ENV_FILE):
                    (folder / name).write_text(release, encoding="utf-8")
            self.assertNotEqual(activate("api-fail", False, "api").returncode, 0)
            assert_current("web")
            api = activate("api", True, "api", False)
            self.assertEqual(api.returncode, 0, api.stderr.decode())
            self.assertEqual((base / "current/web").resolve(), (folder_for("web") / "web").resolve())
            for target in ("new", "old"):
                previous = "api" if target == "new" else "new"
                self.assertNotEqual(activate(target, False, "rollback").returncode, 0)
                assert_current(previous)
                self.assertEqual(activate(target, True, "rollback").returncode, 0)
                assert_current(target)
            (base / "current").unlink()
            self.assertNotEqual(activate("first", False).returncode, 0)
            self.assertFalse((base / "current").is_symlink())


if __name__ == "__main__":
    unittest.main()
