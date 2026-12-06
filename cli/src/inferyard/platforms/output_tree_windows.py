"""Windows directory anchors deny write/delete sharing for the entire path chain.

CreateFileW OPEN_REPARSE_POINT opens the link itself; handle attributes reject it.
Omitting FILE_SHARE_WRITE/DELETE prevents reparse mutation and rename while held.
"""

import os
from pathlib import Path

from inferyard.platforms.output_tree import ChangedDirectory
from inferyard.platforms.windows_api import (
    FileInformation,
    _kernel,
    _long_path,
    close_handle,
    create_file_handle,
    file_info_by_handle,
)

__all__ = ["FileInformation", "WindowsTree"]


class WindowsTree:
    def __init__(self):
        self.handles = []
        self.paths = {}
        self.api = _kernel()

    def info(self, handle):
        return file_info_by_handle(handle, library=self.api)

    def descend(self, parent, name, *, create=False, exclusive=False):
        path = Path(_long_path(self.paths[parent] / name if parent is not None else Path(name)))
        if create:
            try:
                path.mkdir()
            except FileExistsError:
                if exclusive:
                    raise
        handle = create_file_handle(path, 0x80, 1, 3, library=self.api)
        self.handles.append(handle)
        info = self.info(handle)
        if info.attributes & 0x400 or not info.attributes & 0x10:
            raise ChangedDirectory("output reparse point or non-directory")
        self.paths[handle] = path
        return handle

    def identity(self, handle):
        info = self.info(handle)
        return info.volume, (info.index_high << 32) | info.index_low

    def check(self):
        pass

    def file(self, parent, name):
        from inferyard.platforms.platform_io import open_nofollow

        return open_nofollow(self.paths[parent] / name, os.O_WRONLY | os.O_CREAT | os.O_EXCL)

    def close(self):
        for handle in reversed(self.handles):
            close_handle(handle, library=self.api)
