import logging
import os
import sys

LOG_LEVEL = os.environ.get("HMM_LOG_LEVEL", "INFO").upper()


def configure_logging() -> None:
    """Make this package's INFO records reach stdout.

    uvicorn configures only its own ``uvicorn*`` loggers and the root logger has
    no handler, so anything below WARNING emitted here falls through to
    ``logging.lastResort`` and is silently dropped — which is why the per-stage
    route timings were invisible until this ran.

    Deliberately not ``basicConfig``: a handler is attached only when nothing
    else has configured logging. If a host already owns the root logger, raising
    this logger's level is enough for records to propagate into that setup, and
    adding our own handler would duplicate every line.
    """
    package_log = logging.getLogger(__package__ or "hmm_sidecar")
    package_log.setLevel(getattr(logging, LOG_LEVEL, logging.INFO))
    if logging.getLogger().handlers or package_log.handlers:
        return
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(logging.Formatter("%(levelname)s: %(name)s %(message)s"))
    package_log.addHandler(handler)
