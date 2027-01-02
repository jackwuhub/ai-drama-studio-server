"""构建独立的 Windows 安装程序和可手动导入的插件包。"""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parent


def build(out, go):
    out.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as temporary:
        work = Path(temporary)
        payload = work / "payload"
        for kind in ("image", "video"):
            folder = payload / (kind + "_plugins") / ("yuchuang_" + kind)
            (folder / "ui").mkdir(parents=True)
            entry = (ROOT / "plugin_entry.py").read_text().replace("__KIND__", kind)
            entry = entry.replace("from bridge import", "from yuchuang_typetale_bridge import")
            (folder / "main.py").write_text(entry, encoding="utf-8")
            shutil.copyfile(ROOT / "bridge.py", folder / "yuchuang_typetale_bridge.py")
            info = {"name": "禹创图片生成" if kind == "image" else "禹创视频生成",
                    "description": "连接禹创平台生成" + ("图片" if kind == "image" else "视频"),
                    "version": "1.0.0", "author": "禹创工坊", "api_version": 2,
                    "type": kind, "model_family_ui": "self"}
            (folder / "info.json").write_text(json.dumps(info, ensure_ascii=False, indent=2), encoding="utf-8")
            ratio = '<label>画幅比例（可选，按模型支持填写）<input id="aspect_ratio" placeholder="例如 16:9"></label>'
            options = (('<label>图片尺寸（可选，按模型支持填写）<input id="size" placeholder="例如 1024x1024"></label>' + ratio)
                       if kind == "image" else
                       ('<label>分辨率（可选）<input id="resolution" placeholder="例如 720p"></label>' + ratio +
                        '<label>默认时长（秒，分镜未指定时使用）<input id="seconds" type="number" min="1" step="1"></label>'
                        '<label>音轨（按模型支持）<select id="audio"><option value="">使用模型默认值</option>'
                        '<option value="true">开启</option><option value="false">关闭</option></select></label>'))
            html = (ROOT / "settings.html").read_text().replace("__OPTIONS__", options)
            (folder / "ui/index.html").write_text(html, encoding="utf-8")
        archive = work / "payload.zip"
        with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as z:
            for file in sorted(payload.rglob("*")):
                if file.is_file():
                    z.write(file, file.relative_to(payload).as_posix())
        shutil.copyfile(archive, out / "YuChuang-TypeTale-plugins.zip")
        for file in ("install.go", "main_windows.go", "discover.ps1", "picker.ps1"):
            shutil.copyfile(ROOT / "installer" / file, work / file)
        env = os.environ.copy()
        env.update(GOOS="windows", GOARCH="amd64", CGO_ENABLED="0", GO111MODULE="off")
        subprocess.run([go, "build", "-trimpath", "-ldflags=-s -w -H=windowsgui",
                        "-o", str(out / "YuChuang-TypeTale-Setup.exe"), "."],
                       cwd=work, env=env, check=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    build(args.out.resolve(), args.go)
