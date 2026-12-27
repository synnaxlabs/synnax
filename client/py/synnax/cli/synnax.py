#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import argparse
import io
import sys
from collections.abc import Sequence

from synnax.cli.login import log_in
from synnax.cli.logout import log_out
from synnax.cli.tree import add_commands
from synnax.config import PartialOptions
from synnax.version import VERSION

_SCRIPT_HINT = "To log in from a script, give --host and --api-key-stdin."


def _port(raw: str) -> int:
    try:
        port = int(raw)
    except ValueError:
        port = 0
    if not 0 < port < 65536:
        raise argparse.ArgumentTypeError(f"{raw!r} is not a port from 1 to 65535")
    return port


def _log_in(login: argparse.ArgumentParser, args: argparse.Namespace) -> bool:
    if args.api_key_stdin and not args.host:
        login.error("--api-key-stdin requires --host")
    given = PartialOptions()
    if args.host:
        given["host"] = args.host
    if args.port:
        given["port"] = args.port
    if args.insecure:
        given["insecure"] = True
    if args.ca_cert:
        given["ca_cert"] = args.ca_cert
    return log_in(given, api_key_stdin=args.api_key_stdin)


def parser() -> argparse.ArgumentParser:
    """Returns the parser for the sy command."""
    root = argparse.ArgumentParser(prog="sy", description="The Synnax command line.")
    root.add_argument(
        "--version",
        action="version",
        version=f"synnax {VERSION}",
        help="Print the version of the installed Python client and exit.",
    )
    commands = root.add_subparsers(dest="command", required=True)
    login = commands.add_parser(
        "login",
        # An abbreviation would take --api-key KEY as --api-key-stdin.
        allow_abbrev=False,
        help="Log in to a Core and save an API key for scripts on this computer.",
        description=(
            "Prompts for the address and credentials of a Core, creates an API key, "
            "and saves the key and the address. Does not prompt for the options that "
            "you give. With --api-key-stdin, it reads your key and saves it."
        ),
    )
    login.add_argument("--host", help="The host of the Core.")
    login.add_argument("--port", type=_port, help="The port of the Core.")
    tls = login.add_mutually_exclusive_group()
    tls.add_argument(
        "--insecure",
        action="store_true",
        help="Connect without TLS, as to a Core that runs with --insecure.",
    )
    tls.add_argument(
        "--ca-cert",
        metavar="PATH",
        help="The CA certificate of the Core. Defaults to the system roots.",
    )
    login.add_argument(
        "--api-key-stdin",
        action="store_true",
        help="Log in with an API key from standard input. Requires --host.",
    )
    login.set_defaults(run=lambda args: _log_in(login, args))
    logout = commands.add_parser(
        "logout",
        help="Delete the saved Core and its API key from this computer.",
        description=(
            "Deletes the address of the saved Core from the config file and its API "
            "key from the keychain. The key stays valid on the Core."
        ),
    )
    logout.set_defaults(run=lambda _: log_out())
    add_commands(commands)
    return root


def synnax(argv: Sequence[str] | None = None) -> None:
    """Runs the sy command. Exits with a non-zero code when the command fails."""
    for stream in (sys.stdout, sys.stderr):
        # Windows writes to a file or a pipe in a code page that lacks most names.
        if isinstance(stream, io.TextIOWrapper):
            stream.reconfigure(errors="backslashreplace")
    args = parser().parse_args(argv)
    try:
        ok = args.run(args)
    except KeyboardInterrupt:
        print(file=sys.stderr)
        sys.exit(130)
    except EOFError as e:
        hint = "" if sys.stdin.isatty() else f" {_SCRIPT_HINT}"
        print(f"\n{e} Cancelled.{hint}", file=sys.stderr)
        sys.exit(1)
    if not ok:
        sys.exit(1)
