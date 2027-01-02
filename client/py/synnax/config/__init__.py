#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import os
import subprocess
import sys
from collections.abc import Callable, Collection, Mapping
from pathlib import Path
from typing import Any, TypedDict

import keyring
from pydantic import ValidationError as PydanticValidationError

from freighter.exceptions import Unreachable
from synnax.config.clusters import (
    KEYCHAIN_UNAVAILABLE_MSG,
    Cluster,
    Clusters,
    Keyring,
)
from synnax.config.file import File, read_latest
from synnax.exceptions import ConfigurationError, ValidationError
from synnax.options import Options, from_stored, warn_deprecated, without_secure
from x.net import host_port

__all__ = [
    "DEFAULT_PORT",
    "KEYCHAIN_UNAVAILABLE_MSG",
    "OLD_DESKTOP_MSG",
    "Cluster",
    "Clusters",
    "File",
    "Keyring",
    "PartialOptions",
    "RunHelper",
    "config_dirs",
    "default_clusters",
    "load_desktop_options",
    "load_env_options",
    "load_options",
]

NO_HOME_MSG = (
    "Cannot find the home directory that holds the saved logins. Set HOME "
    "(USERPROFILE on Windows), or set SYNNAX_CLIENT_HOST to connect without a saved "
    "login."
)


def _absolute(path: str | None) -> Path | None:
    return Path(path) if path and Path(path).is_absolute() else None


def config_dirs(
    home: Path | None = None,
    env: Mapping[str, str] | None = None,
    platform: str = sys.platform,
    *,
    local: bool = False,
) -> tuple[Path, Path]:
    """Returns the directory where Synnax keeps its config files on this operating
    system, then ~/.synnax, where Synnax 0.62 kept them.

    :param home: The home directory. Defaults to the one of the current user.
    :param env: The environment variables. Defaults to os.environ.
    :param platform: The operating system, as sys.platform names it.
    :param local: Whether the files hold data of this computer only, such as the
        desktop.json of Synnax Desktop. On Windows, they then go in %LOCALAPPDATA%,
        which does not roam, instead of %APPDATA%.
    :raises ConfigurationError: If the home directory is unknown.
    """
    # An unknown home stays "~", a path relative to the working directory.
    home = Path(os.path.expanduser("~")) if home is None else home
    if not home.is_absolute():
        raise ConfigurationError(NO_HOME_MSG)
    env = os.environ if env is None else env
    if platform == "win32":
        var, default = ("LOCALAPPDATA", "Local") if local else ("APPDATA", "Roaming")
        base = _absolute(env.get(var)) or home / "AppData" / default
        current = base / "Synnax"
    elif platform == "darwin":
        current = home / "Library" / "Application Support" / "Synnax"
    else:
        current = (_absolute(env.get("XDG_CONFIG_HOME")) or home / ".config") / "synnax"
    return current, home / ".synnax"


def default_clusters() -> Clusters:
    """Returns the clusters saved in the user's config file and OS keyring.

    :raises ConfigurationError: If the home directory is unknown, or if the config file
        cannot be read.
    """
    current, legacy = config_dirs()
    return Clusters(File(config_dir=current, legacy_dir=legacy), keyring.get_keyring())


OLD_DESKTOP_MSG = (
    "Synnax Desktop saved its API key in an older format. Update Synnax Desktop and "
    "open it."
)

DESKTOP_NOT_RUNNING_MSG = (
    "Synnax Desktop is not running. Open it and try again. To connect to another "
    "Core, give a host and a port."
)

NO_KEY_HELPER_MSG = (
    "Synnax Desktop saved no key helper. Update Synnax Desktop and open it."
)

# A locked keychain can make the key helper wait for a password.
KEY_HELPER_TIMEOUT = 60

RunHelper = Callable[[Path], subprocess.CompletedProcess[str]]
"""Runs the key helper of Synnax Desktop. Raises OSError if the helper cannot start,
and subprocess.TimeoutExpired if it does not exit in time.
"""


def _run_helper(path: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [str(path)],
        stdin=subprocess.DEVNULL,
        capture_output=True,
        encoding="utf-8",
        timeout=KEY_HELPER_TIMEOUT,
        check=False,
    )


def _wrong_shape_msg(path: Path) -> str:
    return (
        f"{path} does not hold the options of Synnax Desktop. Restart Synnax Desktop, "
        "which saves them again."
    )


def _read_desktop_file(path: Path | None) -> tuple[Path, dict[str, Any]] | None:
    paths = (
        [path]
        if path is not None
        else [d / "desktop.json" for d in config_dirs(local=True)]
    )
    read = read_latest(paths)
    if read is None:
        return None
    p, data = read
    try:
        raw: Any = json.loads(data.decode("utf-8"))
    except (json.JSONDecodeError, UnicodeDecodeError) as e:
        raise ConfigurationError(f"{p} is not valid JSON: {e}.") from e
    if not isinstance(raw, dict):
        raise ConfigurationError(_wrong_shape_msg(p))
    return p, raw


def _read_key(helper: Path, run: RunHelper, target: str) -> str:
    try:
        result = run(helper)
    except FileNotFoundError as e:
        raise Unreachable(target=target, message=DESKTOP_NOT_RUNNING_MSG) from e
    except OSError as e:
        raise ConfigurationError(
            f"Cannot run the key helper of Synnax Desktop at {helper}: {e.strerror}. "
            "Update Synnax Desktop and open it."
        ) from e
    except subprocess.TimeoutExpired as e:
        raise ConfigurationError(
            f"The key helper of Synnax Desktop did not exit in {KEY_HELPER_TIMEOUT} "
            "seconds. Unlock the keychain of your operating system and try again."
        ) from e
    if result.returncode != 0:
        line = result.stderr.strip() or f"exit code {result.returncode}"
        raise ConfigurationError(f"The key helper of Synnax Desktop failed: {line}")
    if not (api_key := result.stdout.strip()):
        raise ConfigurationError("The key helper of Synnax Desktop printed no API key.")
    return api_key


def load_desktop_options(
    path: Path | None = None, run: RunHelper = _run_helper
) -> Options | None:
    """Loads the options that Synnax Desktop saved for scripts on this computer: the
    address in a file, and the API key that the key helper named in the file prints.

    :param path: The file Synnax Desktop writes. Defaults to the newer desktop.json in
        config_dirs(local=True).
    :param run: Runs the key helper.
    :returns: The options, or None if Synnax Desktop has saved none.
    :raises ConfigurationError: If the home directory is unknown, if the file exists
        but cannot be read or does not hold the options of a Core, if it names no key
        helper, if the key helper fails, or if an older Synnax Desktop saved the key in
        the file.
    :raises Unreachable: If the key helper is gone.
    """
    read = _read_desktop_file(path)
    if read is None:
        return None
    file, raw = read
    if "api_key" in raw:
        raise ConfigurationError(OLD_DESKTOP_MSG)
    if not (helper := raw.get("api_key_helper")):
        raise ConfigurationError(NO_KEY_HELPER_MSG)
    if not isinstance(helper, str):
        raise ConfigurationError(_wrong_shape_msg(file))
    try:
        opts = Options.model_validate(from_stored(raw))
    except PydanticValidationError as e:
        raise ConfigurationError(_wrong_shape_msg(file)) from e
    api_key = _read_key(Path(helper), run, host_port(opts.host, opts.port))
    return opts.model_copy(update={"api_key": api_key})


_TRUE = ("1", "true", "yes")
_FALSE = ("0", "false", "no")


class PartialOptions(TypedDict, total=False):
    """The connection options that one source sets. A source leaves out the options that
    it does not set.
    """

    host: str
    port: int
    username: str
    password: str
    api_key: str
    insecure: bool
    secure: bool
    """Deprecated: the inverse of insecure."""
    ca_cert: str


# Values from env files and secrets often carry a trailing newline, and an empty value
# usually means an unset variable in Docker Compose or CI.
def _env(env: Mapping[str, str], name: str) -> str:
    return env.get(name, "").strip()


def _env_bool(env: Mapping[str, str], name: str) -> bool | None:
    if not (raw := _env(env, name)):
        return None
    if raw.lower() not in _TRUE + _FALSE:
        raise ValidationError(f"{name} must be true or false, not {raw!r}")
    return raw.lower() in _TRUE


# Each variable the client reads, and the deprecated name it replaces. The Core reads
# its flags from the SYNNAX_ prefix, so in a shared shell the old name can hold a value
# meant for the Core. The new name wins with no warning.
_ENV_ALIASES = (
    ("SYNNAX_CLIENT_HOST", "SYNNAX_HOST"),
    ("SYNNAX_CLIENT_PORT", "SYNNAX_PORT"),
    ("SYNNAX_CLIENT_API_KEY", "SYNNAX_API_KEY"),
    ("SYNNAX_CLIENT_CA_CERT", "SYNNAX_CA_CERT"),
)


def _deprecated_msg(alias: str, name: str) -> str:
    return f"{alias} is deprecated and goes in 0.64. Use {name}."


def _env_value(env: Mapping[str, str], name: str, alias: str) -> tuple[str, str]:
    """Returns the variable that supplies the value, and the value: name when it is
    set, else alias. The value is empty when neither is set.
    """
    if value := _env(env, name):
        return name, value
    return alias, _env(env, alias)


# The options that a deprecated variable name can supply, by their new names.
_ALIAS_FIELDS = {
    "SYNNAX_CLIENT_HOST": "host",
    "SYNNAX_CLIENT_PORT": "port",
    "SYNNAX_CLIENT_API_KEY": "api_key",
}


def _load_env(
    env: Mapping[str, str], given: Collection[str] = ()
) -> tuple[PartialOptions, str | None, dict[str, str]]:
    """Returns the options that the variables set, except a CA certificate from
    SYNNAX_CA_CERT, which it returns on its own. It also returns the message to warn
    with for each option that a deprecated name supplies, so that the caller warns only
    for the values it uses. It does not read the port variables when given holds port,
    or the TLS variables when given holds insecure or ca_cert, because the arguments
    replace them.
    """
    values = {name: _env_value(env, name, alias) for name, alias in _ENV_ALIASES}
    deprecated = {
        field: _deprecated_msg(values[name][0], name)
        for name, field in _ALIAS_FIELDS.items()
        if values[name][1] and values[name][0] != name
    }
    opts = PartialOptions()
    if host := values["SYNNAX_CLIENT_HOST"][1]:
        opts["host"] = host
    if api_key := values["SYNNAX_CLIENT_API_KEY"][1]:
        opts["api_key"] = api_key
    variable, raw_port = values["SYNNAX_CLIENT_PORT"]
    if raw_port and "port" not in given:
        try:
            port = int(raw_port)
        except ValueError:
            port = 0
        if not 0 < port < 65536:
            raise ValidationError(
                f"{variable} must be a port from 1 to 65535, not {raw_port!r}"
            )
        opts["port"] = port
    if "insecure" in given or "ca_cert" in given:
        return opts, None, deprecated
    if (insecure := _env_bool(env, "SYNNAX_CLIENT_INSECURE")) is not None:
        opts["insecure"] = insecure
    elif (secure := _env_bool(env, "SYNNAX_SECURE")) is not None:
        opts["secure"] = secure
    variable, ca_cert = values["SYNNAX_CLIENT_CA_CERT"]
    if not ca_cert:
        return opts, None, deprecated
    if variable == "SYNNAX_CA_CERT":
        return opts, os.path.expanduser(ca_cert), deprecated
    opts["ca_cert"] = os.path.expanduser(ca_cert)
    return opts, None, deprecated


def _check_env_tls(opts: PartialOptions) -> None:
    if "ca_cert" not in opts:
        return
    if opts.get("insecure"):
        fix = "leave SYNNAX_CLIENT_INSECURE out or set it to false"
    elif opts.get("secure") is False:
        fix = "leave SYNNAX_SECURE out or set it to true"
    else:
        return
    raise ValidationError(f"SYNNAX_CLIENT_CA_CERT requires TLS; {fix}")


def _use_old_ca(insecure: bool) -> bool:
    """Returns whether to use SYNNAX_CA_CERT, and warns that it is deprecated when it
    does. The shell of a Core that serves TLS can hold its SYNNAX_CA_CERT, so a client
    without TLS skips that name with no warning.
    """
    if insecure:
        return False
    warn_deprecated(_deprecated_msg("SYNNAX_CA_CERT", "SYNNAX_CLIENT_CA_CERT"))
    return True


def load_env_options(env: Mapping[str, str]) -> PartialOptions:
    """Loads the options in the SYNNAX_CLIENT_HOST, SYNNAX_CLIENT_PORT,
    SYNNAX_CLIENT_API_KEY, SYNNAX_CLIENT_INSECURE, and SYNNAX_CLIENT_CA_CERT environment
    variables. Each deprecated name (SYNNAX_HOST, SYNNAX_PORT, SYNNAX_API_KEY,
    SYNNAX_SECURE, and SYNNAX_CA_CERT) applies only when its new name is unset, with a
    DeprecationWarning. SYNNAX_CA_CERT does not apply when the variables turn TLS off.
    Values are stripped, and an empty value counts as unset.

    :param env: The environment variables, such as os.environ.
    :returns: The options that the variables set.
    :raises ValidationError: If a port or TLS variable that applies is not valid, or if
        SYNNAX_CLIENT_CA_CERT is set and the variables turn TLS off. The message names
        the variable.
    """
    opts, old_ca, deprecated = _load_env(env)
    _check_env_tls(opts)
    for msg in deprecated.values():
        warn_deprecated(msg)
    insecure = opts.get("insecure", not opts.get("secure", True))
    if old_ca is not None and _use_old_ca(insecure):
        opts["ca_cert"] = old_ca
    return opts


def _saved_by_desktop(opts: Options, path: Path | None) -> bool:
    if not opts.api_key:
        return False
    try:
        read = _read_desktop_file(path)
    except ConfigurationError:
        # The file changes only the advice of errors, so a broken one must not break
        # a connection that names its Core.
        return False
    # The address alone tells the Core, so the check runs no key helper.
    if read is None:
        return False
    _, raw = read
    return (raw.get("host"), raw.get("port")) == (opts.host, opts.port)


NO_OPTIONS_MSG = (
    "No host was given and no Core is saved. Give a host, set SYNNAX_CLIENT_HOST, or "
    "log in with `sy login`."
)

NO_CREDENTIALS_MSG = (
    "No credentials were given. Set SYNNAX_CLIENT_API_KEY, or give an API key or a "
    "username and password."
)

NO_SAVED_KEY_MSG = (
    "No API key is saved for {}. A login that a version before 0.61 saved no longer "
    "logs in. Log in again with `sy login`."
)

DEFAULT_PORT = 9090

_CA_NEEDS_TLS_MSG = "ca_cert requires TLS; leave {} out or set it to {}"


def load_options(
    *,
    host: str = "",
    port: int = 0,
    username: str = "",
    password: str = "",
    insecure: bool | None = None,
    secure: bool | None = None,
    ca_cert: str | None = None,
    api_key: str = "",
    env: Mapping[str, str] | None = None,
    clusters: Clusters | None = None,
    desktop_file: Path | None = None,
    run_desktop_helper: RunHelper = _run_helper,
) -> tuple[Options, bool]:
    """Chooses each option from the first source that sets it: the argument, then its
    SYNNAX_CLIENT_* environment variable, then the default. When no argument or variable
    gives a host, the Core that `sy login` saved, or else the Core that Synnax Desktop
    saved, comes before the default. The credentials (api_key, username, password) and
    the TLS options (insecure, ca_cert) each come whole from the first source that sets
    one of them. When no source sets insecure, the client uses TLS. A client without TLS
    ignores the deprecated SYNNAX_CA_CERT.

    :param secure: Deprecated: the inverse of insecure. SYNNAX_SECURE is the same.
    :param env: The environment variables, such as os.environ. Defaults to none.
    :param clusters: The saved logins. Defaults to those of the current user.
    :param desktop_file: The file where Synnax Desktop saves its options. Defaults to
        the newer desktop.json in config_dirs(local=True).
    :param run_desktop_helper: Runs the key helper of Synnax Desktop.
    :returns: The options, and whether they connect to the Core of Synnax Desktop
        other than through a saved login.
    :raises ValidationError: If the environment variables are not valid, if the insecure
        and secure arguments disagree, if the ca_cert argument comes with an argument
        that turns TLS off, or if no source gives a host or credentials.
    :raises ConfigurationError: If no source gives a host and the home directory is
        unknown, if no OS keychain is available to read the key of the saved login, if
        a saved file exists but cannot be read, if the key helper of Synnax Desktop
        fails, or if an older Synnax Desktop left its key in the file.
    :raises Unreachable: If the key helper of Synnax Desktop is gone.
    """
    given = PartialOptions()
    if host:
        given["host"] = host
    if port:
        given["port"] = port
    if username:
        given["username"] = username
    if password:
        given["password"] = password
    if api_key:
        given["api_key"] = api_key
    if insecure is not None:
        given["insecure"] = insecure
    if secure is not None:
        given["secure"] = secure
    if ca_cert:
        given["ca_cert"] = ca_cert
        if insecure:
            raise ValidationError(_CA_NEEDS_TLS_MSG.format("insecure", "False"))
        if secure is False:
            raise ValidationError(_CA_NEEDS_TLS_MSG.format("secure", "True"))
    args = without_secure(given, warn_always=True)
    from_env, old_ca, deprecated = _load_env(env or {}, args.keys())
    _check_env_tls(from_env)
    for field, msg in deprecated.items():
        group = _CREDENTIALS if field in _CREDENTIALS else (field,)
        if not any(k in args for k in group):
            warn_deprecated(msg)
    sources: list[Mapping[str, Any]] = [args, from_env]
    cluster = None
    if "host" not in args and "host" not in from_env:
        if clusters is None:
            clusters = default_clusters()
        cluster = clusters.get()
        saved = (
            cluster.options
            if cluster is not None
            else load_desktop_options(desktop_file, run_desktop_helper)
        )
        if saved is None:
            raise ValidationError(NO_OPTIONS_MSG)
        sources.append(saved.model_dump())
    sources = [without_secure(s) for s in sources]
    merged = _merge(sources)
    if old_ca is not None and _use_old_ca(merged.get("insecure", False)):
        sources[1] = {**sources[1], "ca_cert": old_ca}
        merged = _merge(sources)
    opts = Options.model_validate({"port": DEFAULT_PORT, **merged})
    if not opts.api_key and not opts.username:
        if cluster is not None:
            address = host_port(cluster.options.host, cluster.options.port)
            raise ValidationError(NO_SAVED_KEY_MSG.format(address))
        raise ValidationError(NO_CREDENTIALS_MSG)
    # A saved login at the address of Synnax Desktop is still a login.
    return opts, cluster is None and _saved_by_desktop(opts, desktop_file)


# Each group comes whole from one source, so a password never pairs with another
# source's key, and a CA certificate never outlives the TLS choice of its source.
_CREDENTIALS = ("api_key", "username", "password")
_GROUPS = (_CREDENTIALS, ("insecure", "ca_cert"))


def _merge(sources: list[Mapping[str, Any]]) -> dict[str, Any]:
    merged: dict[str, Any] = {}
    for source in reversed(sources):
        merged.update(source)
    for group in _GROUPS:
        for k in group:
            merged.pop(k, None)
        source = next((s for s in sources if any(k in s for k in group)), {})
        merged.update({k: source[k] for k in group if k in source})
    return merged
