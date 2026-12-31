"""Best effort release notification from the machine running deployment."""
from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
import urllib.error
import urllib.parse
import urllib.request

SECRET_FILE = Path(__file__).resolve().parent.parent / ".local" / "wecom.env"


def notify_release(version, scope, rollback=False, failed=False):
    try:
        if not SECRET_FILE.is_file():
            print("未配置本地企业微信通知，跳过发布提醒。")
            return
        values = dict(line.strip().split("=", 1) for line in SECRET_FILE.read_text().splitlines()
                      if "=" in line and not line.lstrip().startswith("#"))
        url = values.get("APP_WECOM_WEBHOOK_URL", "").strip().strip("\"'")
        parsed = urllib.parse.urlsplit(url)
        if (parsed.scheme != "https" or parsed.netloc != "qyapi.weixin.qq.com"
                or parsed.path != "/cgi-bin/webhook/send"
                or not urllib.parse.parse_qs(parsed.query).get("key")):
            print("本地企业微信通知配置无效，跳过发布提醒。")
            return
        names = {"all": "API、用户端、运营端", "api": "API", "web": "用户端、运营端",
                 "user": "用户端", "admin": "运营端", "website": "官网", "rollback": "回滚范围见发布记录"}
        now = datetime.now(timezone(timedelta(hours=8))).strftime("%Y-%m-%d %H:%M")
        title = "发布未完成" if failed else "版本回滚成功" if rollback else "新版本已发布"
        result_text = "请检查本地发布日志及服务器版本" if failed else "激活检查通过"
        content = f"AI Drama · {title}\n版本　{version}\n范围　{names.get(scope, scope)}\n时间　{now}\n结果　{result_text}"
        request = urllib.request.Request(url, data=json.dumps({"msgtype": "text", "text": {"content": content}}).encode(),
                                         headers={"Content-Type": "application/json"}, method="POST")
        class NoRedirect(urllib.request.HTTPRedirectHandler):
            def redirect_request(self, *args, **kwargs):
                return None
        with urllib.request.build_opener(NoRedirect).open(request, timeout=10) as response:
            result = json.load(response)
        if result.get("errcode") != 0:
            print("企业微信未确认发布提醒送达。")
            return
        print("企业微信发布提醒已发送。")
    except (OSError, ValueError, urllib.error.URLError):
        # Exceptions can contain the webhook URL.
        print("企业微信发布提醒发送失败或结果未知。")
