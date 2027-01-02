#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Protocol
from uuid import UUID

from keyring.errors import InitError, KeyringLocked, NoKeyringError, PasswordDeleteError
from pydantic import ValidationError as PydanticValidationError

from synnax.config.file import File
from synnax.exceptions import ConfigurationError
from synnax.options import Options, from_stored
from x.net import host_port
from x.sensitive import SensitiveModel


class Cluster(SensitiveModel):
    """A saved login.

    :param options: The connection options, with the API key.
    :param created_api_key_id: The id of the API key that the login created. None when
        the user gave the key, or when Synnax 0.62 or older saved the login.
    """

    options: Options
    created_api_key_id: UUID | None = None


class Keyring(Protocol):
    """The OS keychain operations that Clusters uses. keyring.get_keyring() returns
    one.
    """

    def get_password(self, service: str, username: str) -> str | None: ...

    def set_password(self, service: str, username: str, password: str) -> None: ...

    def delete_password(self, service: str, username: str) -> None: ...


KEYCHAIN_UNAVAILABLE_MSG = (
    "No OS keychain is available in this session. Set SYNNAX_CLIENT_HOST and "
    "SYNNAX_CLIENT_API_KEY instead."
)

# keyring's Windows backend raises a pywintypes.error, which is not a KeyringError, with
# this code when the session has no credential store, such as over SSH.
_ERROR_NO_SUCH_LOGON_SESSION = 1312


def _unavailable(e: Exception) -> bool:
    """Returns whether e means that this session cannot use the keychain at all."""
    return (
        isinstance(e, (NoKeyringError, InitError, KeyringLocked))
        or getattr(e, "winerror", None) == _ERROR_NO_SUCH_LOGON_SESSION
    )


_PASSWORD_SERVICE = "synnax"
_API_KEY_SERVICE = "synnax.api_key"


# the entry holds the address, so a key never reaches another Core
def _api_key_entry(key: str, host: str, port: int) -> str:
    return f"{key}@{host}:{port}"


class Clusters:
    """Saves connection options per cluster. The API key lives in the keyring under its
    address and the rest in the config file. Never saves a key anywhere else, and
    deletes the password that a CLI before 0.61 saved.

    Methods raise ConfigurationError when this session has no usable keychain, or when
    the config file does not hold saved logins in the shape that Synnax writes.
    """

    internal: File
    keyring: Keyring

    def __init__(self, config: File, keyring: Keyring):
        self.internal = config
        self.keyring = keyring

    def get(self, key: str = "default") -> Cluster | None:
        """Returns the saved options. Their API key is empty when a CLI before 0.61
        saved them.
        """
        stored = self._stored(key)
        if stored is None:
            return None
        opts = stored.options
        try:
            api_key = self.keyring.get_password(
                _API_KEY_SERVICE, _api_key_entry(key, opts.host, opts.port)
            )
        except Exception as e:
            if not _unavailable(e):
                raise
            address = host_port(opts.host, opts.port)
            raise ConfigurationError(
                f"Cannot read the login saved for {address}. "
                + KEYCHAIN_UNAVAILABLE_MSG
            ) from e
        return Cluster(
            options=Options(
                host=opts.host,
                port=opts.port,
                insecure=opts.insecure,
                ca_cert=opts.ca_cert,
                api_key=api_key or "",
            ),
            created_api_key_id=stored.created_api_key_id,
        )

    def _stored(self, key: str) -> Cluster | None:
        """Returns the login in the config file, without its API key."""
        clusters = self.internal.config.get("clusters", {})
        if not isinstance(clusters, dict):
            raise self.internal.invalid("saved logins")
        stored = clusters.get(key)
        if stored is None:
            return None
        try:
            opts = from_stored(stored["options"])
            return Cluster(
                options=Options(
                    host=opts["host"],
                    port=opts["port"],
                    insecure=opts["insecure"],
                    ca_cert=opts.get("ca_cert"),
                ),
                created_api_key_id=stored.get("created_api_key_id"),
            )
        except (
            AttributeError,
            KeyError,
            TypeError,
            PydanticValidationError,
        ) as e:
            raise self.internal.invalid("a valid saved login") from e

    def set(self, c: Cluster, *, key: str = "default") -> None:
        """Saves the options and their API key, and deletes any saved password. A
        failed save leaves the saved options as they were.
        """
        try:
            self._set(c, key)
        except Exception as e:
            if not _unavailable(e):
                raise
            raise ConfigurationError(KEYCHAIN_UNAVAILABLE_MSG) from e

    def _set(self, c: Cluster, key: str) -> None:
        prev = self._stored(key)
        p = c.model_dump(mode="json", exclude={"options": {"username", "password"}})
        # For readers of Synnax 0.62, which read only secure. Drop it with 0.62 support.
        p["options"]["secure"] = not c.options.insecure
        entry = _api_key_entry(key, c.options.host, c.options.port)
        prev_api_key = self.keyring.get_password(_API_KEY_SERVICE, entry)
        self.keyring.set_password(_API_KEY_SERVICE, entry, p["options"].pop("api_key"))
        try:
            self.internal.set(f"clusters.{key}", p)
        except BaseException:
            if prev_api_key is None:
                self.keyring.delete_password(_API_KEY_SERVICE, entry)
            else:
                self.keyring.set_password(_API_KEY_SERVICE, entry, prev_api_key)
            raise
        stale = [(_PASSWORD_SERVICE, key)]
        if prev is not None:
            prev_entry = _api_key_entry(key, prev.options.host, prev.options.port)
            if prev_entry != entry:
                stale.append((_API_KEY_SERVICE, prev_entry))
        for service, username in stale:
            try:
                self.keyring.delete_password(service, username)
            except PasswordDeleteError:
                pass

    def delete(self, key: str = "default") -> str | None:
        """Deletes the saved options, their API key, and any saved password. A failed
        delete leaves the saved options and API key as they were.

        :returns: The address of the deleted Core, or None when none was saved.
        """
        stored = self._stored(key)
        if stored is None:
            return None
        opts = stored.options
        address = host_port(opts.host, opts.port)
        try:
            self._delete(key, opts)
        except Exception as e:
            if not _unavailable(e):
                raise
            raise ConfigurationError(
                f"Cannot delete the login saved for {address}. No OS keychain is "
                "available in this session. Run `sy logout` in a session that has "
                "one, such as a desktop session on this computer."
            ) from e
        return address

    def _delete(self, key: str, opts: Options) -> None:
        entry = _api_key_entry(key, opts.host, opts.port)
        api_key = self.keyring.get_password(_API_KEY_SERVICE, entry)
        if api_key is not None:
            self.keyring.delete_password(_API_KEY_SERVICE, entry)
        rest = {k: v for k, v in self.internal.get("clusters").items() if k != key}
        try:
            self.internal.set("clusters", rest)
        except BaseException:
            if api_key is not None:
                self.keyring.set_password(_API_KEY_SERVICE, entry, api_key)
            raise
        try:
            self.keyring.delete_password(_PASSWORD_SERVICE, key)
        except PasswordDeleteError:
            pass
