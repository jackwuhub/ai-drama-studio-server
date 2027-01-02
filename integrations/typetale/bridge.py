"""禹创平台与 TypeTale 图片、视频生成接口。"""
import base64
import hashlib
import json
import mimetypes
import os
from pathlib import Path
import time
import tempfile
import urllib.error
import urllib.parse
import urllib.request
import uuid

DEFAULT_BASE = "https://api.yuchuangworks.com"
MAX_JSON = 32 * 1024 * 1024


class BridgeError(Exception):
    pass


class HTTPBridgeError(BridgeError):
    def __init__(self, status, message, task_id=""):
        super().__init__(message)
        self.status = status
        self.task_id = task_id


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def base_url(value):
    value = str(value or DEFAULT_BASE).strip().rstrip("/")
    if value.endswith("/v1"):
        value = value[:-3]
    parsed = urllib.parse.urlsplit(value)
    if (not parsed.hostname or parsed.username or parsed.password or parsed.query or parsed.fragment
            or parsed.scheme != "https" and not (
                parsed.scheme == "http" and parsed.hostname in ("localhost", "127.0.0.1", "::1"))):
        raise BridgeError("接口地址须为 HTTPS 地址。")
    return value


def error_message(status, body):
    try:
        obj = json.loads(body)
        error = obj.get("error", {})
        message = error.get("message", "") if isinstance(error, dict) else ""
    except (ValueError, AttributeError):
        message = ""
    return f"禹创接口 HTTP {status}" + (f"：{str(message)[:300]}" if message else "。")


def request(base, key, path, data=None, content_type=None, extra=None, timeout=180):
    if not str(key or "").strip():
        raise BridgeError("请先在插件设置中填写禹创平台 Key。")
    headers = {"Authorization": "Bearer " + str(key).strip(), "Accept": "application/json"}
    if content_type:
        headers["Content-Type"] = content_type
    if extra:
        headers.update(extra)
    req = urllib.request.Request(base_url(base) + path, data=data, headers=headers)
    try:
        with urllib.request.build_opener(NoRedirect()).open(req, timeout=timeout) as response:
            raw = response.read(MAX_JSON + 1)
            if len(raw) > MAX_JSON:
                raise BridgeError("接口响应超过大小限制。")
            return json.loads(raw), response.headers
    except urllib.error.HTTPError as exc:
        raw = exc.read(8192)
        try:
            detail = json.loads(raw)
            task_id = detail.get("task_id") or detail.get("id") or exc.headers.get("X-Generation-Job-Id") or ""
        except (ValueError, AttributeError):
            task_id = ""
        raise HTTPBridgeError(exc.code, error_message(exc.code, raw), task_id) from None
    except (urllib.error.URLError, TimeoutError, OSError, ValueError):
        raise BridgeError("接口连接或响应异常。提交结果可能未知，请核对原任务，勿重复提交。") from None


def models(base, key, kind):
    data, _ = request(base, key, "/v1/models", timeout=30)
    endpoint = "/v1/images/generations" if kind == "image" else "/v1/videos"
    result = []
    for item in data.get("data", []):
        if not isinstance(item, dict):
            continue
        routes = item.get("api") or []
        if any(r.get("endpoint") in ({endpoint, "/v1/images/edits"} if kind == "image" else {endpoint}) for r in routes if isinstance(r, dict)):
            result.append({"id": item["id"], "name": item.get("name") or item["id"], "api": routes})
    return result


def multipart(fields, files):
    boundary = "yc-" + uuid.uuid4().hex
    chunks = []
    for name, value in fields:
        chunks.append(f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"\r\n\r\n'.encode())
        text = str(value).lower() if isinstance(value, bool) else str(value)
        chunks.extend([text.encode(), b"\r\n"])
    total = 0
    for name, path in files:
        path = Path(path)
        size = path.stat().st_size
        total += size
        if size > 20 * 1024 * 1024 or total > 24 * 1024 * 1024:
            raise BridgeError("参考素材超过上传大小限制。")
        mime = mimetypes.guess_type(path.name)[0] or "application/octet-stream"
        ext = path.suffix.lower()
        if ext not in (".png", ".jpg", ".jpeg", ".webp", ".mp4", ".mp3", ".wav"):
            raise BridgeError("参考素材格式不受支持。")
        chunks.append(f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"; filename="reference{ext}"\r\nContent-Type: {mime}\r\n\r\n'.encode())
        chunks.extend([path.read_bytes(), b"\r\n"])
    chunks.append(f"--{boundary}--\r\n".encode())
    return b"".join(chunks), "multipart/form-data; boundary=" + boundary


def references(value):
    if isinstance(value, str):
        if value:
            yield value
    elif isinstance(value, dict):
        for item in value.values():
            yield from references(item)
    elif isinstance(value, (list, tuple)):
        for item in value:
            yield from references(item)


def unique_refs(value):
    return list(dict.fromkeys(references(value)))


def download(url, destination):
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme not in ("https", "http") or not parsed.hostname or parsed.username or parsed.password:
        raise BridgeError("结果下载地址无效。")
    # 下载地址可能属于对象存储。始终不附带平台 Key。
    dest = Path(destination)
    fd, filename = tempfile.mkstemp(prefix=dest.name + ".", suffix=".part", dir=dest.parent)
    os.close(fd)
    temp = Path(filename)
    try:
        with urllib.request.urlopen(url, timeout=120) as response, temp.open("wb") as output:
            if urllib.parse.urlsplit(response.geturl()).scheme not in ("http", "https"):
                raise BridgeError("结果下载地址无效。")
            while True:
                block = response.read(1024 * 1024)
                if not block:
                    break
                output.write(block)
        os.replace(temp, dest)
    except Exception:
        temp.unlink(missing_ok=True)
        raise BridgeError("结果下载失败，可使用原任务继续下载。") from None


def image_path(path):
    # 保留结果的真实编码，避免把 JPEG 或 WebP 文件命名为 PNG。
    with path.open("rb") as source:
        header = source.read(12)
    if header.startswith(b"\x89PNG\r\n\x1a\n"):
        suffix = ".png"
    elif header.startswith(b"\xff\xd8\xff"):
        suffix = ".jpg"
    elif header.startswith(b"RIFF") and header[8:12] == b"WEBP":
        suffix = ".webp"
    else:
        path.unlink(missing_ok=True)
        raise BridgeError("结果不是受支持的图片格式。")
    actual = path.with_suffix(suffix)
    if actual != path:
        os.replace(path, actual)
    return actual


def atomic_json(path, obj):
    temp = path.with_name(path.name + "." + uuid.uuid4().hex + ".tmp")
    try:
        temp.write_text(json.dumps(obj), encoding="utf-8")
        os.replace(temp, path)
    finally:
        temp.unlink(missing_ok=True)


def output_dir(context):
    path = Path(context.get("output_dir") or context.get("project_path") or ".")
    path.mkdir(parents=True, exist_ok=True)
    return path


def task_identity(kind, context, payload, files, base):
    # 文件内容也参与身份计算，避免同一路径素材变化后复用旧任务。
    digest = hashlib.sha256()
    identity = [kind, base_url(base), context.get("unique_name"), context.get("viewer_index"),
                context.get("generation_round"), context.get("output_position"), payload]
    digest.update(json.dumps(identity, ensure_ascii=False, sort_keys=True, default=str).encode())
    for field, path in files:
        digest.update(field.encode())
        with Path(path).open("rb") as source:
            for block in iter(lambda: source.read(1024 * 1024), b""):
                digest.update(block)
    return digest.hexdigest()


def poll(base, key, task_id, callback=None, deadline_seconds=3600):
    deadline = time.monotonic() + deadline_seconds
    while time.monotonic() < deadline:
        data, _ = request(base, key, "/v1/generations/" + urllib.parse.quote(task_id, safe=""), timeout=40)
        status = data.get("status")
        if status == "completed":
            outputs = (data.get("result") or {}).get("outputs") or []
            urls = [o["url"] for o in outputs if isinstance(o, dict) and o.get("url")]
            if urls:
                return urls
            raise BridgeError("任务已完成，但没有可下载的结果地址。")
        if status == "failed":
            raise BridgeError("原任务生成失败，请在禹创工作台核对任务。")
        if status not in ("queued", "in_progress", "unknown"):
            raise BridgeError("任务状态暂无法确认，请核对原任务。")
        progress = (data.get("progress") or {}).get("percent") if isinstance(data.get("progress"), dict) else None
        if callback:
            if isinstance(progress, (int, float)):
                callback("生成中", max(0, min(100, int(progress))))
            else:
                callback("生成中")
        time.sleep(5)
    raise BridgeError("等待超时，已保留原任务号。再次执行相同任务可继续查询。")


def run(kind, context, params):
    base = base_url(params.get("base_url"))
    key = str(params.get("api_key") or "").strip()
    model = str(params.get("model") or "").strip()
    if not key or not model:
        raise BridgeError("请填写平台 Key 并选择模型。")
    prompt = str(context.get("prompt") or "")
    if not prompt:
        raise BridgeError("提示词为空。")
    out = output_dir(context)
    payload = {"model": model, "prompt": prompt}
    files = []
    ref_source = context.get("reference_images") or {}
    first = context.get("first_frame_path") or (ref_source.get("首帧") if isinstance(ref_source, dict) else None)
    last = context.get("end_frame_path") or (ref_source.get("尾帧") if isinstance(ref_source, dict) else None)
    refs = unique_refs(ref_source)
    if kind == "image":
        if first or last:
            refs = list(dict.fromkeys(refs + [p for p in (first, last) if p]))
        files.extend(("image[]" if len(refs) > 1 else "image", p) for p in refs)
        if params.get("size"):
            payload["size"] = params["size"]
        if params.get("aspect_ratio"):
            payload["aspect_ratio"] = params["aspect_ratio"]
    else:
        seconds = context.get("duration") or params.get("seconds") or params.get("duration")
        if seconds:
            try:
                value = float(seconds)
                payload["seconds"] = int(value)
                if payload["seconds"] < 1 or value != payload["seconds"]:
                    raise ValueError()
            except (TypeError, ValueError):
                raise BridgeError("视频时长必须为正整数秒。") from None
        if params.get("resolution"):
            payload["resolution"] = params["resolution"]
        if str(params.get("audio", "")).lower() in ("true", "false"):
            payload["audio"] = str(params["audio"]).lower() == "true"
        ratio = context.get("aspect_ratio") or params.get("aspect_ratio")
        if ratio:
            payload["aspect_ratio"] = str(ratio)
        videos = unique_refs(context.get("reference_videos"))
        audios = unique_refs(context.get("reference_audios"))
        image_refs = []
        for ref in refs:
            if ref in (first, last):
                continue
            suffix = Path(ref).suffix.lower()
            if suffix == ".mp4":
                videos.append(ref)
            elif suffix in (".mp3", ".wav"):
                audios.append(ref)
            else:
                image_refs.append(ref)
        if first or last or image_refs or videos or audios:
            info, _ = request(base, key, "/v1/models/" + urllib.parse.quote(model, safe=""), timeout=30)
            routes = [r for r in info.get("api", []) if r.get("endpoint") == "/v1/videos"]
            slots = {name for route in routes for name in (route.get("video_uploads") or {})}
            def slot(options):
                return next((name for name in options if name in slots), None)
            for path, options in ((first, ("image", "start_frame")), (last, ("end_frame",))):
                if path:
                    field = slot(options)
                    if not field:
                        raise BridgeError("所选视频模型不支持此首尾帧素材。")
                    files.append((field, path))
                    image_refs = [p for p in image_refs if p != path]
            for paths, options in ((image_refs, ("images", "reference_images")),
                                   (videos, ("videos",)), (audios, ("audios", "audio_reference"))):
                if paths:
                    field = slot(options)
                    if not field:
                        raise BridgeError("所选视频模型不支持所提供的参考素材类型。")
                    files.extend((field, p) for p in dict.fromkeys(paths))
    for _, path in files:
        if not Path(path).is_file():
            raise BridgeError("参考素材文件不存在，请检查项目素材路径。")
    ident = task_identity(kind, context, payload, files, base)
    ledger_dir = out / ".yuchuang-tasks"
    ledger_dir.mkdir(exist_ok=True)
    ledger = ledger_dir / (ident + ".json")
    target = out / (f"{int(context.get('viewer_index') or 0):04d}_yuchuang_{ident[:16]}." + ("png" if kind == "image" else "mp4"))
    for candidate in ([target, target.with_suffix(".jpg"), target.with_suffix(".webp")] if kind == "image" else [target]):
        if candidate.is_file() and candidate.stat().st_size:
            return [str(candidate)]
    if files:
        body, content_type = multipart(payload.items(), files)
    else:
        body, content_type = json.dumps(payload).encode(), "application/json"
    task_id = ""
    if ledger.exists():
        try:
            record = json.loads(ledger.read_text(encoding="utf-8"))
        except (ValueError, OSError):
            raise BridgeError("任务记录正在写入或无法读取，请稍后核对原任务。") from None
        task_id = record.get("id") or ""
        if not task_id:
            raise BridgeError("上次提交结果尚未确认。请先在禹创工作台核对，避免重复扣费。")
    else:
        # 排他创建防止多个工作线程重复提交。
        try:
            with ledger.open("x", encoding="utf-8") as f:
                json.dump({"state": "submitting"}, f)
        except FileExistsError:
            raise BridgeError("任务正在提交或待核对，请稍后查询原任务。") from None
        headers = {"Idempotency-Key": "typetale-" + ident}
        if kind == "image":
            headers["Prefer"] = "respond-async"
        path = "/v1/images/edits" if kind == "image" and files else (
            "/v1/images/generations" if kind == "image" else "/v1/videos")
        try:
            response, response_headers = request(base, key, path, body, content_type, headers)
        except HTTPBridgeError as exc:
            if exc.task_id:
                atomic_json(ledger, {"id": exc.task_id})
            elif exc.status in (400, 401, 403, 404, 413, 415, 422):
                ledger.unlink(missing_ok=True)
            raise
        task_id = response.get("id") or response.get("task_id") or response_headers.get("X-Generation-Job-Id") or ""
        if task_id:
            atomic_json(ledger, {"id": task_id})
        if kind == "image" and response.get("data"):
            item = response["data"][0]
            if item.get("b64_json"):
                raw = base64.b64decode(item["b64_json"], validate=True)
                temp = target.with_suffix(".part")
                temp.write_bytes(raw)
                os.replace(temp, target)
                return [str(image_path(target))]
            if item.get("url"):
                download(item["url"], target)
                return [str(image_path(target))]
        if not task_id:
            raise BridgeError("提交响应缺少任务号，请在禹创工作台核对。")
    urls = poll(base, key, task_id, context.get("progress_callback"))
    download(urls[0], target)
    return [str(image_path(target) if kind == "image" else target)]
