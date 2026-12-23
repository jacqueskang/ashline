"""Ashline thin metadata-only Python SDK."""

from ._context import context
from ._event import SDK_VERSION
from ._record import record
from ._wrap import wrap

__version__ = SDK_VERSION

__all__ = ["__version__", "context", "record", "wrap"]
