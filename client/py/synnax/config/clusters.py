#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any, Protocol
from uuid import UUID

from keyring.errors import InitError, KeyringLocked, NoKeyringError, PasswordDeleteError
from pydantic import BaseModel

from synnax.config.file import File
from synnax.exceptions import ConfigurationError
from synnax.options import Options, from_stored
from x.net import host_port


class Cluster(BaseModel):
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
    address and the rest in the config file. Reads a password that an older CLI saved,
    so that connecting can replace it with a key. Never saves a key anywhere else.

    Methods raise ConfigurationError when this session has no usable keychain.
    """

    internal: File
    keyring: Keyring

    def __init__(self, config: File, keyring: Keyring):
        self.internal = config
        self.keyring = keyring

    def get(self, key: str = "default") -> Cluster | None:
        c = self.internal.get(f"clusters.{key}")
        if c is None:
            return None
        opts = c["options"]
        try:
            return self._get(key, c)
        except Exception as e:
            if not _unavailable(e):
                raise
            address = host_port(opts["host"], opts["port"])
            raise ConfigurationError(
                f"Cannot read the login saved for {address}. "
                + KEYCHAIN_UNAVAILABLE_MSG
            ) from e

    def _get(self, key: str, stored: dict[str, Any]) -> Cluster:
        opts = from_stored(stored["options"])
        api_key = self.keyring.get_password(
            _API_KEY_SERVICE, _api_key_entry(key, opts["host"], opts["port"])
        )
        if api_key:
            # A saved key wins over a username left by an interrupted migration.
            return Cluster(
                options=Options(
                    host=opts["host"],
                    port=opts["port"],
                    insecure=opts["insecure"],
                    ca_cert=opts.get("ca_cert"),
                    api_key=api_key,
                ),
                created_api_key_id=stored.get("created_api_key_id"),
            )
        pwd = self.keyring.get_password(_PASSWORD_SERVICE, key) or ""
        return Cluster(options=Options(**opts, password=pwd))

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
        prev = self.internal.get(f"clusters.{key}.options")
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
            prev_entry = _api_key_entry(key, prev["host"], prev["port"])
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
        opts = self.internal.get(f"clusters.{key}.options")
        if opts is None:
            return None
        address = host_port(opts["host"], opts["port"])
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

    def _delete(self, key: str, opts: dict[str, Any]) -> None:
        entry = _api_key_entry(key, opts["host"], opts["port"])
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
