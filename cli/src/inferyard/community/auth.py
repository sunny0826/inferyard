"""Supabase GitHub OAuth (Loopback PKCE) and cross-process locked credential storage."""

from __future__ import annotations

import base64
import contextlib
import hashlib
import json
import os
import secrets
import tempfile
import threading
import urllib.error
import urllib.parse
import urllib.request
import webbrowser
from datetime import UTC, datetime
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from collections.abc import Generator

    from inferyard.contracts.json_digest import JSONRecord, JSONValue

DEFAULT_SUPABASE_URL = "https://qyztxpuzteyninwldgps.supabase.co"
DEFAULT_SUPABASE_PUBLISHABLE_KEY = "sb_publishable_MejSflK2ir3KutLfGXVn1g_JW5yUgsy"
DEFAULT_COMMUNITY_WEBSITE_URL = "https://local-ai.guoxudong.io"


def supabase_url() -> str:
    return (os.environ.get("INFERYARD_SUPABASE_URL") or DEFAULT_SUPABASE_URL).strip().rstrip("/")


def supabase_publishable_key() -> str:
    return (
        os.environ.get("INFERYARD_SUPABASE_PUBLISHABLE_KEY") or DEFAULT_SUPABASE_PUBLISHABLE_KEY
    ).strip()


def community_website_url() -> str:
    return (
        os.environ.get("INFERYARD_COMMUNITY_WEBSITE_URL") or DEFAULT_COMMUNITY_WEBSITE_URL
    ).strip().rstrip("/")


def auth_credentials_path() -> Path:
    env_path = os.environ.get("INFERYARD_AUTH_PATH", "").strip()
    if env_path:
        return Path(env_path)
    if os.name == "nt":
        base = os.environ.get("APPDATA", "").strip() or str(Path.home() / "AppData" / "Roaming")
        return Path(base) / "InferYard" / "auth.json"
    base = os.environ.get("XDG_CONFIG_HOME", "").strip() or str(Path.home() / ".config")
    return Path(base) / "inferyard" / "auth.json"


@contextlib.contextmanager
def _credentials_lock(creds_path: Path) -> Generator[None]:
    creds_path.parent.mkdir(parents=True, exist_ok=True)
    lock_path = Path(f"{creds_path}.lock")
    with lock_path.open("a+b") as lock_file:
        if os.name == "nt":
            import msvcrt

            lock_file.seek(0)
            msvcrt.locking(lock_file.fileno(), msvcrt.LK_LOCK, 1)
            try:
                yield
            finally:
                lock_file.seek(0)
                msvcrt.locking(lock_file.fileno(), msvcrt.LK_UNLCK, 1)
        else:
            import fcntl

            fcntl.flock(lock_file.fileno(), fcntl.LOCK_EX)
            try:
                yield
            finally:
                fcntl.flock(lock_file.fileno(), fcntl.LOCK_UN)


def _read_creds_unlocked(creds_path: Path) -> JSONRecord | None:
    if not creds_path.is_file():
        return None
    try:
        doc = json.loads(creds_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    if not isinstance(doc, dict):
        return None
    saved_url = str(doc.get("supabase_url") or "").strip().rstrip("/")
    if saved_url != supabase_url():
        return None
    return doc


def _write_creds_atomic(creds_path: Path, payload: JSONRecord) -> None:
    creds_path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix="auth.", suffix=".tmp", dir=str(creds_path.parent))
    tmp_path = Path(tmp_name)
    try:
        if os.name != "nt":
            os.fchmod(fd, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(payload, handle, ensure_ascii=False, indent=2)
            handle.write("\n")
        tmp_path.replace(creds_path)
    except Exception:
        tmp_path.unlink(missing_ok=True)
        raise


def _http_json(
    url: str, *, method: str = "GET", headers: dict[str, str], body: JSONRecord | None = None,
    timeout: float = 15.0,
) -> tuple[int, JSONRecord]:
    data = json.dumps(body).encode("utf-8") if body is not None else None
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            parsed = json.loads(raw) if raw.strip() else {}
            return resp.status, parsed if isinstance(parsed, dict) else {}
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", errors="replace")
        fallback: JSONRecord = {"error": raw[:200]}
        try:
            parsed = json.loads(raw) if raw.strip() else {}
        except ValueError:
            return exc.code, fallback
        return exc.code, parsed if isinstance(parsed, dict) else fallback


def _github_identity_from_entry(item: JSONValue) -> tuple[str, str]:
    if not isinstance(item, dict) or item.get("provider") != "github":
        return "", ""
    id_data = item.get("identity_data")
    if not isinstance(id_data, dict):
        return "", ""
    login = str(id_data.get("user_name") or id_data.get("preferred_username") or "")
    return login, str(id_data.get("avatar_url") or "")


def _extract_github_identity(doc: JSONRecord) -> tuple[str, str]:
    identities = doc.get("identities")
    if isinstance(identities, list):
        for item in identities:
            login, avatar = _github_identity_from_entry(item)
            if login:
                return login, avatar
    meta = doc.get("user_metadata")
    if isinstance(meta, dict):
        return (
            str(meta.get("user_name") or meta.get("preferred_username") or ""),
            str(meta.get("avatar_url") or ""),
        )
    return "", ""


def _fetch_user_profile(access_token: str) -> tuple[str, str, str]:
    status, doc = _http_json(
        f"{supabase_url()}/auth/v1/user",
        headers={"apikey": supabase_publishable_key(), "Authorization": f"Bearer {access_token}"},
    )
    if status != 200 or not isinstance(doc.get("id"), str):
        raise RuntimeError(f"supabase_user_fetch_failed: HTTP {status}")
    login, avatar = _extract_github_identity(doc)
    return str(doc["id"]), login, avatar


def _pkce_pair() -> tuple[str, str]:
    verifier = base64.urlsafe_b64encode(secrets.token_bytes(32)).rstrip(b"=").decode("ascii")
    digest = hashlib.sha256(verifier.encode("ascii")).digest()
    challenge = base64.urlsafe_b64encode(digest).rstrip(b"=").decode("ascii")
    return verifier, challenge


def _wait_loopback_code(timeout: float, open_browser: bool, challenge: str) -> tuple[str, str]:
    result: dict[str, str] = {}
    done = threading.Event()

    class _Handler(BaseHTTPRequestHandler):
        def do_GET(self) -> None:  # noqa: N802
            parsed = urllib.parse.urlparse(self.path)
            if parsed.path != "/auth/callback":
                self.send_response(404)
                self.end_headers()
                return
            qs = urllib.parse.parse_qs(parsed.query)
            if "error" in qs:
                result["error"] = qs.get("error_description", qs["error"])[0]
            elif "code" in qs:
                result["code"] = qs["code"][0]
            else:
                result["error"] = "missing_oauth_code"
            body = "<h2>InferYard Login Complete</h2><p>You may close this tab.</p>".encode()
            self.send_response(200 if "code" in result else 400)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            done.set()

        def log_message(self, format: str, *args: JSONValue) -> None:  # noqa: A002
            _ = (format, args)

    server = HTTPServer(("127.0.0.1", 0), _Handler)
    port = server.server_address[1]
    redirect_uri = f"http://127.0.0.1:{port}/auth/callback"
    params = urllib.parse.urlencode(
        {
            "provider": "github",
            "redirect_to": redirect_uri,
            "code_challenge": challenge,
            "code_challenge_method": "s256",
        }
    )
    auth_url = f"{supabase_url()}/auth/v1/authorize?{params}"
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        if open_browser:
            webbrowser.open(auth_url)
        if not done.wait(timeout):
            raise TimeoutError("oauth_callback_timeout")
    finally:
        server.shutdown()
        server.server_close()
    if "error" in result:
        raise RuntimeError(f"oauth_callback_error: {result['error']}")
    return result["code"], auth_url


def login_with_github(*, timeout: float = 180.0, open_browser: bool = True) -> JSONRecord:
    """Authenticate via Supabase GitHub OAuth Loopback PKCE and store shared credentials."""
    verifier, challenge = _pkce_pair()
    code, _ = _wait_loopback_code(timeout, open_browser, challenge)
    status, token_doc = _http_json(
        f"{supabase_url()}/auth/v1/token?grant_type=pkce",
        method="POST",
        headers={"apikey": supabase_publishable_key(), "Content-Type": "application/json"},
        body={"auth_code": code, "code_verifier": verifier},
    )
    if status != 200 or not token_doc.get("access_token") or not token_doc.get("refresh_token"):
        raise RuntimeError(f"pkce_exchange_failed: HTTP {status}")
    access_token = str(token_doc["access_token"])
    refresh_token = str(token_doc["refresh_token"])
    user_id, github_login, avatar_url = _fetch_user_profile(access_token)
    creds: JSONRecord = {
        "schema_version": 1,
        "supabase_url": supabase_url(),
        "access_token": access_token,
        "refresh_token": refresh_token,
        "user_id": user_id,
        "github_login": github_login,
        "avatar_url": avatar_url,
        "updated_at": datetime.now(UTC).isoformat(),
    }
    path = auth_credentials_path()
    with _credentials_lock(path):
        _write_creds_atomic(path, creds)
    return {
        "authenticated": True,
        "user_id": user_id,
        "github_login": github_login,
        "credentials_path": str(path),
        "workspace_url": f"{community_website_url()}/me",
    }


def auth_status() -> JSONRecord:
    path = auth_credentials_path()
    with _credentials_lock(path):
        doc = _read_creds_unlocked(path)
    if not doc or not doc.get("access_token"):
        return {"authenticated": False, "credentials_path": str(path)}
    return {
        "authenticated": True,
        "user_id": str(doc.get("user_id") or ""),
        "github_login": str(doc.get("github_login") or ""),
        "avatar_url": str(doc.get("avatar_url") or ""),
        "updated_at": str(doc.get("updated_at") or ""),
        "credentials_path": str(path),
        "workspace_url": f"{community_website_url()}/me",
    }


def logout() -> JSONRecord:
    path = auth_credentials_path()
    removed = False
    with _credentials_lock(path):
        if path.is_file():
            path.unlink()
            removed = True
    return {"authenticated": False, "removed": removed, "credentials_path": str(path)}


def refresh_access_token() -> JSONRecord:
    """Re-read, refresh, and atomically persist shared credentials under a cross-process lock."""
    path = auth_credentials_path()
    with _credentials_lock(path):
        doc = _read_creds_unlocked(path)
        if not doc or not doc.get("refresh_token"):
            raise RuntimeError("not_authenticated")
        status, token_doc = _http_json(
            f"{supabase_url()}/auth/v1/token?grant_type=refresh_token",
            method="POST",
            headers={"apikey": supabase_publishable_key(), "Content-Type": "application/json"},
            body={"refresh_token": str(doc["refresh_token"])},
        )
        if status != 200 or not token_doc.get("access_token") or not token_doc.get("refresh_token"):
            raise RuntimeError(f"token_refresh_failed: HTTP {status}")
        access_token = str(token_doc["access_token"])
        refresh_token = str(token_doc["refresh_token"])
        user_id, github_login, avatar_url = _fetch_user_profile(access_token)
        updated: JSONRecord = {
            "schema_version": 1,
            "supabase_url": supabase_url(),
            "access_token": access_token,
            "refresh_token": refresh_token,
            "user_id": user_id,
            "github_login": github_login,
            "avatar_url": avatar_url,
            "updated_at": datetime.now(UTC).isoformat(),
        }
        _write_creds_atomic(path, updated)
        return updated


def load_access_token() -> str:
    path = auth_credentials_path()
    with _credentials_lock(path):
        doc = _read_creds_unlocked(path)
    token = str(doc.get("access_token") or "") if doc else ""
    if not token:
        raise RuntimeError("not_authenticated")
    return token
