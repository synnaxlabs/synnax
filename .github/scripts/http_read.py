#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reads a URL, with a retry of the errors that pass."""

import http.client
import time
import urllib.error
import urllib.request
from collections.abc import Callable

WAITS = (10.0, 30.0)


def _read(request: str | urllib.request.Request, timeout: float) -> bytes:
    with urllib.request.urlopen(request, timeout=timeout) as response:
        body: bytes = response.read()
    return body


def read(
    request: str | urllib.request.Request,
    timeout: float = 30,
    sleep: Callable[[float], None] = time.sleep,
) -> bytes:
    """Returns the body of the response. Tries three times on a network error, a 429, or
    a 5xx, then raises the last error. Any other HTTP error raises at once. A request
    can arrive two times, so it must be safe to repeat."""
    for wait in WAITS:
        try:
            return _read(request, timeout)
        # OSError covers URLError, HTTPError, timeouts, and resets.
        except (OSError, http.client.HTTPException) as err:
            if (
                isinstance(err, urllib.error.HTTPError)
                and err.code != 429
                and err.code < 500
            ):
                raise
            sleep(wait)
    return _read(request, timeout)
