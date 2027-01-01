#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import socket
import ssl
from pathlib import Path

from keyring.errors import KeyringError

from freighter.exceptions import NoTLS, RequiresTLS, Timeout, Unreachable
from synnax import Synnax
from synnax.auth import api_key_id
from synnax.cli.prompt import Prompt
from synnax.config import DEFAULT_PORT, Cluster, Clusters, PartialOptions
from synnax.exceptions import AuthError, Busy, ConfigurationError
from synnax.options import Options
from x.exceptions import Error
from x.net import host_port


def _absolute(path: str) -> str | None:
    return str(Path(path).expanduser().resolve()) if path else None


def _ask_port(prompt: Prompt) -> int:
    """Asks for the port until the answer is from 1 to 65535."""
    while True:
        port = prompt.ask_int("Port", default=DEFAULT_PORT)
        if 0 < port < 65536:
            return port
        prompt.error(f"{port} is not a port from 1 to 65535.")


def _prompt_client_options(prompt: Prompt, given: PartialOptions) -> Options:
    """Prompts for each option that given does not set."""
    prompt.info("Enter your Synnax connection parameters:")
    host = given.get("host") or prompt.ask("Host", default="localhost")
    port = given.get("port") or _ask_port(prompt)
    username = prompt.ask("Username", default="synnax")
    password = prompt.secret("Password")
    path = given.get("ca_cert", "")
    insecure = given.get("insecure", False)
    if not insecure and not path:
        insecure = prompt.confirm("Connect without TLS?")
        if not insecure:
            path = prompt.ask("CA certificate path (empty for system roots)")
    ca_cert = _absolute(path)
    return Options(
        host=host,
        port=port,
        username=username,
        password=password,
        insecure=insecure,
        ca_cert=ca_cert,
    )


def _save_api_key(
    client: Synnax, *, opts: Options, clusters: Clusters, prompt: Prompt
) -> None:
    """Saves opts with an API key in place of the username and password. The key is the
    one in opts, or else a new one for the logged-in user, as long-lived as the Core
    allows. Deletes a new key when it is not saved. Once the key is saved, deletes the
    key it replaces when the saved login records that it created that key, and the same
    account on the same Core owns it. Warns when that last deletion fails, because the
    login has succeeded.
    """
    previous = clusters.get()
    token, created = opts.api_key, None
    if not token:
        token, created = client.auth.api_keys.create(
            name=f"Python CLI on {socket.gethostname()}"
        )
    cluster = Cluster(
        options=Options(
            host=opts.host,
            port=opts.port,
            insecure=opts.insecure,
            ca_cert=opts.ca_cert,
            api_key=token,
        ),
        created_api_key_id=None if created is None else created.key,
    )
    try:
        clusters.set(cluster)
    except (OSError, KeyringError, ConfigurationError) as e:
        if clusters.get() == cluster:
            # The save worked, and only the cleanup of the old login failed.
            prompt.error(f"Saved the API key, but cannot delete the old login: {e}")
            return
        if created is None:
            raise
        try:
            client.auth.api_keys.delete(created.key)
        except Error as cleanup:
            e.add_note(f"The new API key {created.key} is still on the Core: {cleanup}")
        raise
    if (
        previous is None
        or previous.created_api_key_id is None
        or previous.options.api_key in ("", token)
        or (previous.options.host, previous.options.port) != (opts.host, opts.port)
    ):
        return
    previous_key = api_key_id(previous.options.api_key)
    # The config file and the keychain can hold halves of two logins that overlapped.
    if previous_key != previous.created_api_key_id:
        return
    try:
        # A key another account saved is not ours to delete.
        if any(k.key == previous_key for k in client.auth.api_keys.retrieve()):
            client.auth.api_keys.delete(previous_key)
    except Error as e:
        prompt.error(f"Saved the new API key, but cannot delete the old one: {e}")


def _connect(prompt: Prompt, *, opts: Options) -> Synnax | None:
    try:
        client = Synnax(**opts.model_dump())
    except NoTLS:
        prompt.error(
            f"The Core at {host_port(opts.host, opts.port)} does not use TLS. If it "
            "runs with --insecure, run `sy login` again with --insecure."
        )
        return None
    except RequiresTLS:
        prompt.error(
            f"The Core at {host_port(opts.host, opts.port)} uses TLS. Run `sy login` "
            "again with TLS. If this computer does not trust the certificate of the "
            "Core, give its CA certificate with --ca-cert."
        )
        return None
    except Unreachable as e:
        prompt.error(str(e))
        return None
    except Timeout:
        prompt.error(f"No response from Core at {host_port(opts.host, opts.port)}")
        return None
    except Busy:
        prompt.error(
            f"The Core at {host_port(opts.host, opts.port)} is too busy to check the "
            "credentials. Try again later."
        )
        return None
    except AuthError:
        prompt.error("Invalid credentials")
        return None
    except (FileNotFoundError, ssl.SSLError) as e:
        if opts.ca_cert is None:
            raise
        prompt.error(f"Cannot load the CA certificate at {opts.ca_cert}: {e}")
        return None
    prompt.info("Connection successful!")
    return client


def _close(prompt: Prompt, client: Synnax) -> None:
    try:
        client.close()
    except Error as e:
        prompt.error(
            f"Cannot end the login session, so it stays until it idles out: {e}"
        )


def log_in(
    prompt: Prompt, clusters: Clusters, given: PartialOptions | None = None
) -> bool:
    """Connects and saves an API key for the logged-in user to clusters. Prints why a
    login fails.

    :param given: The connection parameters that need no prompt. With an api_key, the
        login asks no question and saves that key, so given must hold the host.
    :returns: Whether the login succeeded.
    """
    given = PartialOptions() if given is None else given
    if given.get("api_key"):
        ca_cert = _absolute(given.get("ca_cert", ""))
        options = Options.model_validate(
            {"port": DEFAULT_PORT, **given, "ca_cert": ca_cert}
        )
    else:
        options = _prompt_client_options(prompt, given)
    synnax = _connect(prompt, opts=options)
    if synnax is None:
        return False
    try:
        _save_api_key(synnax, opts=options, clusters=clusters, prompt=prompt)
    except ConfigurationError as e:
        prompt.error(" ".join([str(e), *getattr(e, "__notes__", [])]))
        return False
    except (OSError, KeyringError, Error) as e:
        notes = getattr(e, "__notes__", [])
        prompt.error(" ".join([f"Cannot save the API key: {e}", *notes]))
        return False
    finally:
        _close(prompt, synnax)
    prompt.info(_SUCCESSFUL_LOGIN)
    return True


_SUCCESSFUL_LOGIN = """Saved an API key. You can now use the Synnax Client
without having to log in. To connect to the Core in a Python shell, use the following:

from synnax import Synnax
client = Synnax()
"""
