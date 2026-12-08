"""Return an application token for a trusted local skill-cli credential source."""

import json
import os
import sys
from urllib.request import HTTPRedirectHandler, Request, build_opener


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


PROVIDERS = {
    "dingtalk": (
        "https://api.dingtalk.com/v1.0/oauth2/accessToken",
        {"appKey": "DINGTALK_APP_KEY", "appSecret": "DINGTALK_APP_SECRET"},
        "accessToken",
    ),
    "feishu": (
        "https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal",
        {"app_id": "FEISHU_APP_ID", "app_secret": "FEISHU_APP_SECRET"},
        "tenant_access_token",
    ),
}


def get_token(provider):
    endpoint, fields, token_field = PROVIDERS[provider]
    values = {field: os.environ[variable] for field, variable in fields.items()}
    if not all(values.values()):
        raise ValueError("Missing application credential")
    request = Request(endpoint, json.dumps(values).encode(), {"Content-Type": "application/json"})
    with build_opener(NoRedirect()).open(request, timeout=8) as response:
        body = response.read(64 * 1024 + 1)
    if len(body) > 64 * 1024:
        raise ValueError("Token response is too large")
    result = json.loads(body)
    if not isinstance(result, dict) or (provider == "feishu" and result.get("code") != 0):
        raise ValueError("Token endpoint rejected the request")
    token = result[token_field]
    if not isinstance(token, str) or not token or any(ord(ch) < 33 or ord(ch) == 127 for ch in token):
        raise ValueError("Invalid access token")
    return token


if __name__ == "__main__":
    try:
        if len(sys.argv) != 2:
            raise ValueError("Expected one provider name")
        token = get_token(sys.argv[1])
    except (OSError, ValueError, KeyError, TypeError):
        print("Could not obtain an application token. Check app credentials and network access.", file=sys.stderr)
        sys.exit(1)
    print(token)
