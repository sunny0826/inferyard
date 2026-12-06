"""Platform-specific file publication, preserving exclusive creation and no-follow opens."""

import os
import stat
from pathlib import Path


from inferyard._io import sync_directory as sync_directory


def filesystem_path(path):
    """Use extended Windows paths for long files without changing stored names."""
    path = Path(path)
    if os.name == "nt" and len(str(path.absolute())) >= 248:
        from inferyard.platforms.windows_api import _long_path

        return Path(_long_path(path))
    return path


def plain_path(path):
    """Strip Windows extended-length prefixes for path comparisons without altering I/O opens."""
    value = str(path)
    if value.startswith("\\\\?\\UNC\\"):
        return Path("\\\\" + value[8:])
    if value.startswith("\\\\?\\"):
        return Path(value[4:])
    return Path(value)


def resolved_within(path, root):
    return plain_path(filesystem_path(path).resolve()).is_relative_to(
        plain_path(filesystem_path(root).resolve())
    )


def open_nofollow(path, flags, mode=0o600):
    if os.name != "nt":
        return os.open(path, flags | os.O_NOFOLLOW, mode)
    from inferyard.platforms.windows_api import open_file

    return open_file(Path(path), flags)


def is_reparse(info):
    return bool(getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT)


def publish(temporary, path, overwrite):
    if os.name == "nt":
        from inferyard.platforms.windows_api import move_file

        move_file(temporary, path, overwrite)
    elif overwrite:
        os.replace(temporary, path)
    else:
        os.link(temporary, path)
        temporary.unlink()


def durability():
    return {
        "file_contents": "fsync",
        "snapshot_publication": "MoveFileExW:WRITE_THROUGH"
        if os.name == "nt"
        else "link_or_replace",
        "directory_fsync": os.name != "nt",
    }


def common_data_root():
    """System-wide Windows lock location, independent of user environment variables."""
    import ctypes
    from ctypes import wintypes

    query = ctypes.WinDLL("shell32", use_last_error=True).SHGetFolderPathW
    query.argtypes = [wintypes.HWND, ctypes.c_int, wintypes.HANDLE, wintypes.DWORD, wintypes.LPWSTR]
    query.restype = ctypes.c_long
    result = ctypes.create_unicode_buffer(260)
    if query(None, 0x0023, None, 0, result) != 0 or not result.value:
        raise OSError("windows_common_data_unavailable")
    return Path(result.value)
