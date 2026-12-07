#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import argparse
import sys
from collections.abc import Callable, Sequence
from importlib.metadata import version

from synnax.cli.login import log_in
from synnax.cli.logout import log_out

_COMMANDS: dict[str, Callable[[], bool]] = {"login": log_in, "logout": log_out}


def parser() -> argparse.ArgumentParser:
    """Returns the parser for the sy command."""
    root = argparse.ArgumentParser(prog="sy", description="The Synnax command line.")
    root.add_argument(
        "--version",
        action="version",
        version=f"synnax {version('synnax')}",
        help="Print the version of the installed Python client and exit.",
    )
    commands = root.add_subparsers(dest="command", required=True)
    commands.add_parser(
        "login",
        help="Log in to a Core and save an API key for scripts on this computer.",
        description=(
            "Prompts for the address and credentials of a Core, creates an API key, "
            "and saves the key and the address."
        ),
    )
    commands.add_parser(
        "logout",
        help="Delete the saved Core and its API key from this computer.",
        description=(
            "Deletes the address of the saved Core from the config file and its API "
            "key from the keychain. The key stays valid on the Core."
        ),
    )
    return root


def synnax(argv: Sequence[str] | None = None) -> None:
    """Runs the sy command. Exits with a non-zero code when the command fails."""
    args = parser().parse_args(argv)
    try:
        ok = _COMMANDS[args.command]()
    except KeyboardInterrupt:
        print(file=sys.stderr)
        sys.exit(130)
    except EOFError:
        print("\nNo input. Cancelled.", file=sys.stderr)
        sys.exit(1)
    if not ok:
        sys.exit(1)
