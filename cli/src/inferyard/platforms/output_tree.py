"""Operation-scoped directory anchors; never follow a replaced output ancestor."""

import os
from contextlib import contextmanager
from pathlib import Path


class ChangedDirectory(FileExistsError):
    pass


class PosixTree:
    def __init__(self):
        self.handles, self.edges = [], []

    def descend(self, parent, name, *, create=False, exclusive=False):
        if create:
            try:
                os.mkdir(name, dir_fd=parent)
            except FileExistsError:
                if exclusive:
                    raise
        fd = os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent)
        self.handles.append(fd)
        if parent is not None:
            self.edges.append((parent, name, fd))
        return fd

    def identity(self, handle):
        info = os.fstat(handle)
        return info.st_dev, info.st_ino

    def check(self):
        for parent, name, fd in self.edges:
            info = os.stat(name, dir_fd=parent, follow_symlinks=False)
            if (info.st_dev, info.st_ino) != self.identity(fd):
                raise ChangedDirectory("output directory changed")

    def file(self, parent, name):
        return os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=parent)

    def close(self):
        for fd in reversed(self.handles):
            os.close(fd)


class WindowsTree:
    """Windows directory anchors deny write/delete sharing for the entire path chain."""

    def __init__(self):
        from inferyard.platforms.windows_api import _kernel

        self.handles, self.paths, self.api = [], {}, _kernel()

    def info(self, handle):
        from inferyard.platforms.windows_api import file_info_by_handle

        return file_info_by_handle(handle, library=self.api)

    def descend(self, parent, name, *, create=False, exclusive=False):
        from inferyard.platforms.windows_api import _long_path, create_file_handle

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
        from inferyard.platforms.windows_api import close_handle

        for handle in reversed(self.handles):
            close_handle(handle, library=self.api)


@contextmanager
def anchored(path, identity=None, *, create=False):
    """Hold every ancestor until all writes and path-identity checks have completed."""
    tree = WindowsTree() if os.name == "nt" else PosixTree()
    path = Path(path)
    try:
        handle = tree.descend(None, path.anchor)
        for index, part in enumerate(path.parts[1:]):
            last = index == len(path.parts) - 2
            handle = tree.descend(handle, part, create=create and last, exclusive=create and last)
        if identity is not None and tree.identity(handle) != identity:
            raise ChangedDirectory("output root changed")
        yield tree, handle
        tree.check()
    finally:
        tree.close()
