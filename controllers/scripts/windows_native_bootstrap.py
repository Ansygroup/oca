"""Select patched native extensions ahead of Windows Python's built-ins."""

from importlib.machinery import ExtensionFileLoader, PathFinder
import os
import sys


_PATCHED_MODULES = ('zlib', 'pyexpat', '_elementtree')
_NATIVE_DIRECTORY = getattr(sys, '_MEIPASS', os.path.dirname(os.path.abspath(__file__)))


class _PatchedNativeFinder:
    def find_spec(self, fullname, path=None, target=None):
        if fullname not in _PATCHED_MODULES:
            return None
        spec = PathFinder.find_spec(fullname, [_NATIVE_DIRECTORY])
        if spec is None or not isinstance(spec.loader, ExtensionFileLoader):
            raise ImportError(f'Patched native extension is missing: {fullname} in {_NATIVE_DIRECTORY}')
        return spec


try:
    sys.meta_path.insert(0, _PatchedNativeFinder())
    # A startup dependency may already have imported a built-in. Replace it
    # before application modules can retain references to the old extension.
    for _name in _PATCHED_MODULES:
        sys.modules.pop(_name, None)
    import zlib
    import pyexpat
    import _elementtree
except Exception as _error:
    # Python otherwise logs and ignores errors from sitecustomize.
    raise SystemExit(f'Cannot load patched Windows native modules: {_error}') from _error
