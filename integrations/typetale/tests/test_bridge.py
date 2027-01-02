import base64
from email import policy
from email.parser import BytesParser
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import importlib.util
import json
from pathlib import Path
import tempfile
import threading
import unittest

SPEC = importlib.util.spec_from_file_location("yc_bridge", Path(__file__).resolve().parents[1] / "bridge.py")
bridge = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(bridge)
PNG = b"\x89PNG\r\n\x1a\n" + b"test image"


class Server(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def send(self, data, status=200, content_type="application/json"):
        raw = json.dumps(data).encode() if content_type == "application/json" else data
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        self.server.calls.append(("GET", self.path, self.headers.get("Authorization")))
        if self.path == "/asset":
            self.send(PNG, content_type="image/png")
        elif self.path == "/v1/models":
            self.send({"data": [{"id": "img", "api": [{"endpoint": "/v1/images/generations"}]},
                                {"id": "vid", "api": [{"endpoint": "/v1/videos"}]}]})
        elif self.path == "/v1/models/vid":
            self.send({"api": [{"endpoint": "/v1/videos", "video_uploads": {"images": {}, "end_frame": {}}}]})
        elif self.path == "/v1/generations/job":
            self.send({"status": "completed", "result": {"outputs": [{"url": self.server.base + "/asset"}]}})
        else:
            self.send({}, 404)

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        self.server.calls.append(("POST", self.path, self.headers.get("Authorization")))
        self.server.body = body
        self.server.content_type = self.headers.get("Content-Type")
        if self.server.reject:
            self.send({"error": {"message": "bad key"}}, 401)
        elif self.server.unknown:
            self.send({"status": "unknown"}, 202)
        elif self.server.inline:
            self.send({"data": [{"b64_json": base64.b64encode(PNG).decode()}]})
        else:
            self.send({"id": "job", "status": "queued"}, 202)


class BridgeTests(unittest.TestCase):
    def setUp(self):
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Server)
        self.server.base = "http://127.0.0.1:" + str(self.server.server_port)
        self.server.calls = []
        self.server.reject = self.server.unknown = self.server.inline = False
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.tmp = tempfile.TemporaryDirectory()
        self.context = {"output_dir": self.tmp.name, "prompt": "小狗", "viewer_index": 1}
        self.params = {"base_url": self.server.base, "api_key": "test-key", "model": "img"}

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()
        self.tmp.cleanup()

    def test_models_and_image_resume(self):
        self.assertEqual([m["id"] for m in bridge.models(self.server.base, "test-key", "image")], ["img"])
        result = bridge.run("image", self.context, self.params)
        self.assertEqual(Path(result[0]).read_bytes(), PNG)
        self.assertEqual(bridge.run("image", self.context, self.params), result)
        self.assertEqual(sum(method == "POST" for method, _, _ in self.server.calls), 1)
        self.assertIn(("GET", "/asset", None), self.server.calls)

    def test_video_reference_multipart(self):
        ref = Path(self.tmp.name) / "ref.png"
        ref.write_bytes(PNG)
        self.context["reference_images"] = {"参考图片MAP": {1: str(ref)}}
        self.context["duration"] = 5
        self.params["model"] = "vid"
        result = bridge.run("video", self.context, self.params)
        self.assertTrue(Path(result[0]).exists())
        message = BytesParser(policy=policy.default).parsebytes(
            ("Content-Type: " + self.server.content_type + "\r\n\r\n").encode() + self.server.body)
        names = [part.get_param("name", header="content-disposition") for part in message.iter_parts()]
        self.assertEqual(names, ["model", "prompt", "seconds", "images"])

    def test_unknown_submission_never_reposts(self):
        self.server.unknown = True
        with self.assertRaises(bridge.BridgeError):
            bridge.run("image", self.context, self.params)
        with self.assertRaises(bridge.BridgeError):
            bridge.run("image", self.context, self.params)
        self.assertEqual(sum(method == "POST" for method, _, _ in self.server.calls), 1)

    def test_rejected_key_can_be_corrected(self):
        self.server.reject = True
        with self.assertRaises(bridge.HTTPBridgeError):
            bridge.run("image", self.context, self.params)
        self.server.reject = False
        self.server.inline = True
        self.assertEqual(Path(bridge.run("image", self.context, self.params)[0]).read_bytes(), PNG)

    def test_unsafe_base_and_image_edit(self):
        with self.assertRaises(bridge.BridgeError):
            bridge.base_url("http://example.com")
        ref = Path(self.tmp.name) / "ref.png"
        ref.write_bytes(PNG)
        self.context["reference_images"] = {1: str(ref)}
        bridge.run("image", self.context, self.params)
        self.assertIn(("POST", "/v1/images/edits", "Bearer test-key"), self.server.calls)


if __name__ == "__main__":
    unittest.main()
