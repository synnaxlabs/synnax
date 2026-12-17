#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import getpass
import sys

from synnax import config
from synnax.cli import connect
from synnax.cli.prompt import Prompt
from synnax.config import PartialOptions
from synnax.exceptions import ConfigurationError


def _read_api_key(prompt: Prompt) -> str:
    # A terminal would echo the key, so a person gets a masked prompt.
    if sys.stdin.isatty():
        return prompt.secret("API key").strip()
    # Windows editors can start the file with a byte order mark.
    return sys.stdin.buffer.read().decode("utf-8-sig").strip()


def log_in(given: PartialOptions | None = None, *, api_key_stdin: bool = False) -> bool:
    """Logs the user into a Core and saves an API key and the connection parameters.

    :param given: The connection parameters that need no prompt.
    :param api_key_stdin: Whether to log in with an API key from standard input, and
        save that key, instead of creating one. In a terminal, a masked prompt reads
        the key. The login asks for nothing else, so given must hold the host.
    :returns: Whether the login succeeded.
    """
    given = PartialOptions() if given is None else given.copy()
    # The standard getpass reads the terminal, and on Windows the console, even when
    # stdin is a pipe. A frontend such as Jupyter replaces it with a masked prompt.
    masked = sys.stdin.isatty() or getpass.getpass.__module__ != "getpass"
    read_secret = getpass.getpass if masked else input
    prompt = Prompt(read_secret=read_secret)
    try:
        clusters = config.default_clusters()
    except ConfigurationError as e:
        prompt.error(str(e))
        return False
    if api_key_stdin:
        try:
            api_key = _read_api_key(prompt)
        except UnicodeDecodeError:
            prompt.error("The API key on standard input is not UTF-8 text.")
            return False
        if not api_key:
            prompt.error("No API key on standard input.")
            return False
        given["api_key"] = api_key
    return connect.log_in(prompt, clusters, given)
