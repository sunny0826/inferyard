"""Read-only socket/file ownership evidence via psutil/libproc, with lsof fallback."""

from __future__ import annotations

import ipaddress
import socket
import subprocess

from inferyard.errors import PreflightError

_DEFAULT_SUBPROCESS_RUN = subprocess.run


def _format_lsof_host(ip: str) -> str:
    if ip in ("0.0.0.0", "::"):
        return "*"
    if ":" in ip and not ip.startswith("["):
        return f"[{ip}]"
    return ip


def socket_record(pid: int, fd_val: int, family_code: int, ip: str, port: int, status: str) -> dict:
    return {
        "p": int(pid),
        "f": str(fd_val),
        "t": "IPv6" if family_code == int(socket.AF_INET6) else "IPv4",
        "P": "TCP",
        "n": f"{_format_lsof_host(ip)}:{port}",
        "T": f"ST={status}",
    }


def parse_lsof_records(output: str, *, strict_pid_fd: bool = False) -> list[dict]:
    records, current, owner = [], None, None
    for field in output.split("\0"):
        field = field.lstrip("\n")
        if not field:
            continue
        key, value = field[0], field[1:]
        if key in ("p", "f") and current is not None:
            records.append(current)
            current = None
        if key == "p":
            owner = int(value)
            if strict_pid_fd and owner < 1:
                raise ValueError
        elif key == "f":
            if owner is None or (strict_pid_fd and not value):
                raise ValueError
            current = {"p": owner, "f": value}
        elif current is not None:
            if key == "T" and not value.startswith("ST="):
                continue
            if key in current:
                raise ValueError
            current[key] = value
        elif strict_pid_fd:
            raise ValueError
    if current is not None:
        records.append(current)
    return records


def tcp_listener_records(pid: int) -> list[dict]:
    """Read listening/TCP sockets of one PID via psutil (~0.02 ms), falling back to lsof."""
    if subprocess.run is not _DEFAULT_SUBPROCESS_RUN:
        return _lsof_subprocess_records(pid, ["-iTCP", "-sTCP:LISTEN"])
    from inferyard.platforms.macos_native import psutil_module

    psutil = psutil_module()
    try:
        conns = psutil.Process(pid).net_connections(kind="tcp")
    except (psutil.AccessDenied, AttributeError, NotImplementedError):
        return _lsof_subprocess_records(pid, ["-iTCP", "-sTCP:LISTEN"])
    except (psutil.NoSuchProcess, OSError, ValueError, psutil.Error) as exc:
        raise PreflightError("listener_identity_unavailable") from exc
    rows: list[dict] = []
    for conn in conns:
        laddr = getattr(conn, "laddr", None)
        if not laddr:
            continue
        ip, port = (laddr[0], laddr[1]) if isinstance(laddr, tuple) else (laddr.ip, laddr.port)
        fd_val = getattr(conn, "fd", -1)
        rows.append(
            socket_record(
                pid,
                fd_val if fd_val is not None and fd_val >= 0 else len(rows),
                getattr(conn, "family", socket.AF_INET),
                ip,
                port,
                getattr(conn, "status", ""),
            )
        )
    return rows


def _lsof_subprocess_records(pid, selectors):
    try:
        result = subprocess.run(
            ["/usr/sbin/lsof", "-nP", "-a", "-p", str(pid), *selectors, "-F0pftPDinT"],
            capture_output=True,
            text=True,
            timeout=2,
        )
        if (
            result.returncode not in (0, 1)
            or result.stderr.strip()
            or (result.returncode == 1 and result.stdout.strip())
        ):
            raise PreflightError("listener_identity_unavailable")
        return parse_lsof_records(result.stdout)
    except (OSError, UnicodeError, ValueError, subprocess.TimeoutExpired) as exc:
        raise PreflightError("listener_identity_unavailable") from exc


def lsof_records(pid, selectors):
    if (
        subprocess.run is _DEFAULT_SUBPROCESS_RUN
        and selectors
        and all(s.startswith(("-iTCP", "-sTCP:")) for s in selectors)
    ):
        return tcp_listener_records(pid)
    return _lsof_subprocess_records(pid, selectors)


def matching_listener(row, address, port):
    try:
        target = ipaddress.ip_address(address)
        if row.get("P") != "TCP" or row.get("T") != "ST=LISTEN":
            return False
        if row.get("t") != ("IPv6" if target.version == 6 else "IPv4"):
            return False
        host, separator, raw_port = row.get("n", "").rpartition(":")
        if not separator or not raw_port.isdecimal() or int(raw_port) != port:
            return False
        host = host.removeprefix("[").removesuffix("]")
        if host == "*":
            return True
        local = ipaddress.ip_address(host)
        return local.version == target.version and (local == target or local.is_unspecified)
    except ValueError:
        return False


def mapped_file(pid, identity, rows=None):
    """Match a text mapping in a same-check view, or perform an independent read."""
    if rows is None and subprocess.run is _DEFAULT_SUBPROCESS_RUN:
        from inferyard.platforms.macos_native import has_mapped_inode

        native = has_mapped_inode(pid, identity.device, identity.inode)
        if native is not None:
            return native
    try:
        return any(
            row.get("p") == pid
            and row.get("f") == "txt"
            and row.get("t") == "REG"
            and int(row.get("D", ""), 16) == identity.device
            and int(row.get("i", "")) == identity.inode
            for row in (rows if rows is not None else _lsof_subprocess_records(pid, ["-d", "txt"]))
        )
    except ValueError:
        return False
