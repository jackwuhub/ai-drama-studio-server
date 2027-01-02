"""由构建脚本为图片和视频插件分别生成入口。"""
import os
import sys

sys.path.insert(0, os.path.dirname(__file__))
sys.path.append(os.path.dirname(os.path.dirname(__file__)))
sys.path.append(os.path.dirname(os.path.dirname(os.path.dirname(__file__))))
from plugin_utils import load_plugin_config
from bridge import BridgeError, DEFAULT_BASE, models, run

KIND = "__KIND__"
NAME = "禹创图片生成" if KIND == "image" else "禹创视频生成"
DEFAULTS = {"base_url": DEFAULT_BASE, "api_key": "", "model": "", "size": "", "resolution": "", "seconds": ""}


def get_info():
    return {"name": NAME, "description": "使用禹创平台模型生成" + ("图片" if KIND == "image" else "视频"),
            "version": "1.0.0", "author": "禹创工坊", "model_family_ui": "self"}


def get_params():
    result = DEFAULTS.copy()
    result.update(load_plugin_config(__file__))
    return result


def handle_action(action, data=None):
    if action != "list_models":
        return {"ok": False, "error": "未知操作"}
    data = data or {}
    try:
        return {"ok": True, "models": models(data.get("base_url"), data.get("api_key"), KIND)}
    except BridgeError as exc:
        return {"ok": False, "error": str(exc)}


def generate(context):
    try:
        return run(KIND, context, context.get("plugin_params") or get_params())
    except BridgeError as exc:
        raise RuntimeError("PLUGIN_ERROR:::" + str(exc)) from None
