#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import http.client
import json
import threading
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import override
from uuid import UUID, uuid4

import pytest
from keyring.errors import KeyringError

import synnax as sy
from synnax.cli import connect
from synnax.config import (
    KEYCHAIN_UNAVAILABLE_MSG,
    Cluster,
    Clusters,
    File,
    PartialOptions,
)
from synnax.exceptions import ConfigurationError
from synnax.options import Options
from tests.cli.scripted import Scripted
from tests.memory_keyring import MemoryKeyring, NoKeychain
from tests.user import create_user


class WinError(Exception):
    """Has the shape of pywintypes.error, which only exists on Windows."""

    def __init__(self, winerror: int):
        super().__init__(winerror, "CredRead", "error")
        self.winerror = winerror


class NoLogonSessionKeyring(MemoryKeyring):
    """Fails as the Windows backend does in a session with no credential store. 1312
    is ERROR_NO_SUCH_LOGON_SESSION.
    """

    def __init__(self, winerror: int = 1312):
        super().__init__()
        self._winerror = winerror

    @override
    def get_password(self, service: str, username: str) -> str | None:
        raise WinError(self._winerror)


class UndeletableKeyring(MemoryKeyring):
    @override
    def delete_password(self, service: str, username: str) -> None:
        raise KeyringError("locked")


@pytest.fixture
def keyring() -> MemoryKeyring:
    return MemoryKeyring()


@pytest.fixture
def clusters(tmp_path: Path, keyring: MemoryKeyring) -> Clusters:
    return Clusters(File(config_dir=tmp_path), keyring)


def save_legacy_password(
    clusters: Clusters, keyring: MemoryKeyring, opts: Options
) -> None:
    clusters.internal.set(
        "clusters.default",
        {"options": opts.model_dump(exclude={"password", "api_key"})},
    )
    keyring.set_password("synnax", "default", opts.password)


def block_config_writes(clusters: Clusters) -> None:
    """Replaces the config file with a directory. Opening it for writing then raises
    IsADirectoryError on POSIX and PermissionError on Windows."""
    path = clusters.internal.config_file
    path.unlink(missing_ok=True)
    path.mkdir()


@pytest.mark.cli
class TestNoKeychain:
    def test_get_without_a_saved_login(self, tmp_path: Path) -> None:
        """Should return None without using the keychain when nothing is saved."""
        assert Clusters(File(config_dir=tmp_path), NoKeychain()).get() is None

    def test_get_a_saved_login(self, tmp_path: Path) -> None:
        """Should name the saved Core and point to the environment variables."""
        config = File(config_dir=tmp_path)
        Clusters(config, MemoryKeyring()).set(
            Cluster(options=Options(host="core.lab", port=9090, api_key="syk_k"))
        )
        with pytest.raises(ConfigurationError) as e:
            Clusters(config, NoKeychain()).get()
        assert str(e.value) == (
            "Cannot read the login saved for core.lab:9090. " + KEYCHAIN_UNAVAILABLE_MSG
        )

    def test_set(self, tmp_path: Path) -> None:
        """Should save nothing, not even to the config file."""
        clusters = Clusters(File(config_dir=tmp_path), NoKeychain())
        with pytest.raises(ConfigurationError, match=KEYCHAIN_UNAVAILABLE_MSG):
            clusters.set(Cluster(options=Options(host="h", port=1, api_key="syk_k")))
        assert clusters.internal.get("clusters.default") is None

    def test_windows_session_without_a_credential_store(self, tmp_path: Path) -> None:
        """Should treat the Windows no-logon-session error as no keychain."""
        clusters = Clusters(File(config_dir=tmp_path), NoLogonSessionKeyring())
        with pytest.raises(ConfigurationError, match=KEYCHAIN_UNAVAILABLE_MSG):
            clusters.set(Cluster(options=Options(host="h", port=1, api_key="syk_k")))

    def test_other_windows_errors_propagate(self, tmp_path: Path) -> None:
        """Should leave a Windows error with another code as it is."""
        clusters = Clusters(File(config_dir=tmp_path), NoLogonSessionKeyring(5))
        with pytest.raises(WinError) as e:
            clusters.set(Cluster(options=Options(host="h", port=1, api_key="syk_k")))
        assert e.value.winerror == 5


@pytest.mark.cli
class TestClustersConfig:
    def test_set_saves_api_key(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should keep the key in the keyring and out of the config file."""
        clusters.set(Cluster(options=Options(host="h", port=1, api_key="syk_secret")))
        assert keyring.values == {("synnax.api_key", "default@h:1"): "syk_secret"}
        assert "api_key" not in clusters.internal.get("clusters.default.options")
        got = clusters.get()
        assert got is not None
        assert got.options == Options(host="h", port=1, api_key="syk_secret")

    @pytest.mark.parametrize("created", [uuid4(), None])
    def test_set_saves_the_created_key_id(
        self, clusters: Clusters, tmp_path: Path, created: UUID | None
    ) -> None:
        """Should read back the id of the key that the login created from disk."""
        cluster = Cluster(
            options=Options(host="h", port=1, api_key="syk_k"),
            created_api_key_id=created,
        )
        clusters.set(cluster)
        reloaded = Clusters(File(config_dir=tmp_path), clusters.keyring)
        assert reloaded.get() == cluster

    def test_get_a_login_with_no_created_key_id(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should read a login that Synnax 0.62 saved, with no created key."""
        clusters.internal.set(
            "clusters.default", {"options": {"host": "h", "port": 1, "insecure": True}}
        )
        keyring.set_password("synnax.api_key", "default@h:1", "syk_k")
        saved = clusters.get()
        assert saved is not None
        assert saved.options.api_key == "syk_k"
        assert saved.created_api_key_id is None

    def test_set_deletes_password(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should delete a password an older CLI saved."""
        save_legacy_password(
            clusters,
            keyring,
            Options(host="h", port=1, username="u", password="p"),
        )
        clusters.set(Cluster(options=Options(host="h", port=1, api_key="k")))
        assert ("synnax", "default") not in keyring.values
        assert "username" not in clusters.internal.get("clusters.default.options")

    def test_get_after_interrupted_migration(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should connect with a saved key even when the config file still holds the
        old username and the keyring the old password.
        """
        save_legacy_password(
            clusters,
            keyring,
            Options(host="h", port=1, username="u", password="p"),
        )
        keyring.set_password("synnax.api_key", "default@h:1", "syk_secret")
        got = clusters.get()
        assert got is not None
        assert got.options == Options(host="h", port=1, api_key="syk_secret")

    def test_set_new_address(self, clusters: Clusters, keyring: MemoryKeyring) -> None:
        """Should delete the key of the old address once the new one is saved."""
        clusters.set(Cluster(options=Options(host="a", port=1, api_key="ka")))
        clusters.set(Cluster(options=Options(host="b", port=1, api_key="kb")))
        assert keyring.values == {("synnax.api_key", "default@b:1"): "kb"}

    def test_set_failed_write_keeps_old_pair(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should keep the old address with its own key when the config write fails."""
        clusters.set(Cluster(options=Options(host="a", port=1, api_key="ka")))
        block_config_writes(clusters)
        with pytest.raises((IsADirectoryError, PermissionError)):
            clusters.set(Cluster(options=Options(host="b", port=1, api_key="kb")))
        assert keyring.values == {("synnax.api_key", "default@a:1"): "ka"}
        got = clusters.get()
        assert got is not None
        assert got.options == Options(host="a", port=1, api_key="ka")

    def test_set_failed_write_keeps_password(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should keep a password an older CLI saved when the config write fails."""
        opts = Options(host="h", port=1, username="u", password="p")
        save_legacy_password(clusters, keyring, opts)
        block_config_writes(clusters)
        with pytest.raises((IsADirectoryError, PermissionError)):
            clusters.set(Cluster(options=Options(host="h", port=1, api_key="k")))
        assert keyring.values == {("synnax", "default"): "p"}
        got = clusters.get()
        assert got is not None
        assert got.options == Options(host="h", port=1)

    @pytest.mark.parametrize("insecure", [True, False])
    def test_set_saves_both_tls_fields(
        self, clusters: Clusters, insecure: bool
    ) -> None:
        """Should save insecure, and secure for Synnax 0.62, which reads only secure."""
        opts = Options(host="h", port=1, insecure=insecure, api_key="k")
        clusters.set(Cluster(options=opts))
        saved = clusters.internal.get("clusters.default.options")
        assert (saved["insecure"], saved["secure"]) == (insecure, not insecure)
        got = clusters.get()
        assert got is not None
        assert got.options == opts

    def test_get_keeps_ca_cert(self, clusters: Clusters) -> None:
        """Should keep the CA certificate saved with an API key."""
        opts = Options(host="h", port=1, ca_cert="/ca.pem", api_key="k")
        clusters.set(Cluster(options=opts))
        got = clusters.get()
        assert got is not None
        assert got.options == opts

    def test_get_ignores_legacy_password(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should read no credentials from a password that a CLI before 0.61 saved."""
        opts = Options(host="h", port=1, username="u", password="p")
        save_legacy_password(clusters, keyring, opts)
        got = clusters.get()
        assert got is not None
        assert got.options == Options(host="h", port=1)


def key_ids(client: sy.Synnax) -> set[UUID]:
    return {k.key for k in client.auth.api_keys.retrieve()}


# What a login calls. The forwarder below sends a request only to one of these paths.
LOGIN_PATHS = (
    "/api/v1/connectivity/check",
    "/api/v1/auth/session/create",
    "/api/v1/auth/session/delete",
    "/api/v1/auth/api-key/create",
    "/api/v1/auth/api-key/retrieve",
    "/api/v1/auth/api-key/delete",
)


class RefusingCore:
    """Forwards each request of a login to the Core at host and port, and refuses those
    to the endpoints in `refused`.
    """

    host = "127.0.0.1"
    port: int
    refused: set[str]

    def __init__(self, host: str, port: int) -> None:
        refused: set[str] = set()
        self.refused = refused

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                [path] = [p for p in LOGIN_PATHS if p == self.path.rstrip("/")]
                if any(path.endswith(e) for e in refused):
                    err = {"type": sy.AccessDenied.TYPE, "data": "refused"}
                    self._answer(400, json.dumps(err).encode())
                    return
                core = http.client.HTTPConnection(host, port, timeout=10)
                core.request("POST", f"{path}/", body, dict(self.headers))
                res = core.getresponse()
                self._answer(res.status, res.read())
                core.close()

            def _answer(self, status: int, body: bytes) -> None:
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            @override
            def log_message(self, format: str, *args: object) -> None:
                pass

        self._server = ThreadingHTTPServer((self.host, 0), Handler)
        self.port = int(self._server.server_address[1])
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()

    def close(self) -> None:
        self._server.shutdown()
        self._server.server_close()
        self._thread.join(10)


@pytest.fixture
def refusing_core(login_info: tuple[str, int, str, str]) -> Iterator[RefusingCore]:
    host, port, _, _ = login_info
    core = RefusingCore(host, port)
    yield core
    core.close()


@pytest.fixture
def before(client: sy.Synnax) -> Iterator[set[UUID]]:
    """The IDs of the API keys on the Core before the test. Deletes the keys that the
    test made."""
    ids = key_ids(client)
    yield ids
    if made := key_ids(client) - ids:
        client.auth.api_keys.delete(*made)


def given_key(
    client: sy.Synnax, host: str, port: int, name: str = "given"
) -> tuple[PartialOptions, UUID]:
    """Creates an API key, and returns the options that give it and its ID."""
    token, key = client.auth.api_keys.create(name)
    return PartialOptions(host=host, port=port, insecure=True, api_key=token), key.key


@pytest.mark.cli
class TestLogin:
    @pytest.mark.usefixtures("before")
    def test_saves_api_key(
        self,
        clusters: Clusters,
        keyring: MemoryKeyring,
        login_info: tuple[str, int, str, str],
    ) -> None:
        """Should save an API key in place of the password it logged in with."""
        host, port, username, password = login_info
        user = Scripted(host, port, username, password, "y")
        assert connect.log_in(user.prompt, clusters)
        assert user.out.getvalue().endswith(
            "\n\nfrom synnax import Synnax\nclient = Synnax()\n\n"
        )
        saved = clusters.get()
        assert saved is not None
        assert saved.options.api_key.startswith("syk_")
        assert saved.options.username == ""
        assert ("synnax", "default") not in keyring.values

    @pytest.mark.usefixtures("before")
    def test_key_never_expires_without_a_limit(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
    ) -> None:
        """Should save a key that never expires when the Core sets no limit."""
        host, port, username, password = login_info
        assert connect.log_in(
            Scripted(host, port, username, password, "y").prompt, clusters
        )
        saved = clusters.get()
        assert saved is not None
        key = sy.auth.api_key_id(saved.options.api_key)
        [record] = [k for k in client.auth.api_keys.retrieve() if k.key == key]
        assert record.expires == sy.Timestamp.MAX

    def test_replaces_previous_key(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        before: set[UUID],
    ) -> None:
        """Should delete the key an earlier login saved once the new one is saved."""
        host, port, username, password = login_info
        answers = (host, port, username, password, "y")
        assert connect.log_in(Scripted(*answers).prompt, clusters)
        first = clusters.get()
        assert first is not None
        assert connect.log_in(Scripted(*answers).prompt, clusters)
        second = clusters.get()
        assert second is not None
        assert second.options.api_key != first.options.api_key
        remaining = key_ids(client) - before
        assert remaining == {sy.auth.api_key_id(second.options.api_key)}

    def test_saves_a_given_key(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        before: set[UUID],
    ) -> None:
        """Should save the given key, ask nothing, and create no key."""
        host, port, _, _ = login_info
        given, key = given_key(client, host, port)
        user = Scripted()
        assert connect.log_in(user.prompt, clusters, given)
        assert user.questions == []
        saved = clusters.get()
        assert saved is not None
        assert saved.options.api_key == given["api_key"]
        assert key_ids(client) == before | {key}

    @pytest.mark.usefixtures("before")
    def test_never_deletes_a_given_key(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
    ) -> None:
        """Should keep a given key on the Core when the same key, and then a created
        key, replaces it, and when the save fails.
        """
        host, port, username, password = login_info
        given, key = given_key(client, host, port)
        for _ in range(2):
            assert connect.log_in(Scripted().prompt, clusters, given)
            assert key in key_ids(client)
        answers = (host, port, username, password, "y")
        assert connect.log_in(Scripted(*answers).prompt, clusters)
        assert key in key_ids(client)
        block_config_writes(clusters)
        user = Scripted()
        assert not connect.log_in(user.prompt, clusters, given)
        assert user.err.getvalue().startswith("Cannot save the API key:")
        assert key in key_ids(client)

    @pytest.mark.usefixtures("before")
    def test_keeps_a_given_key_that_an_overlapping_login_saved(
        self,
        clusters: Clusters,
        tmp_path: Path,
        keyring: MemoryKeyring,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
    ) -> None:
        """Should keep a given key that another login saved after this one read the
        config file."""
        host, port, username, password = login_info
        answers = (host, port, username, password, "y")
        assert connect.log_in(Scripted(*answers).prompt, clusters)
        overlapping = Clusters(File(config_dir=tmp_path), keyring)
        given, key = given_key(client, host, port)
        assert connect.log_in(Scripted().prompt, overlapping, given)
        assert connect.log_in(Scripted(*answers).prompt, clusters)
        assert key in key_ids(client)

    @pytest.mark.usefixtures("before")
    def test_keeps_the_key_of_a_login_with_no_created_key_id(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
    ) -> None:
        """Should keep the key of a login that Synnax 0.62 saved."""
        host, port, username, password = login_info
        token, key = client.auth.api_keys.create("old")
        old = Options(host=host, port=port, insecure=True, api_key=token)
        clusters.set(Cluster(options=old))
        answers = (host, port, username, password, "y")
        assert connect.log_in(Scripted(*answers).prompt, clusters)
        assert key.key in key_ids(client)

    def test_given_key_replaces_a_created_key(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        before: set[UUID],
    ) -> None:
        """Should delete the key an earlier login created when a given key of the same
        account replaces it."""
        host, port, username, password = login_info
        answers = (host, port, username, password, "y")
        assert connect.log_in(Scripted(*answers).prompt, clusters)
        given, key = given_key(client, host, port)
        assert connect.log_in(Scripted().prompt, clusters, given)
        assert key_ids(client) == before | {key}

    def test_rejects_an_invalid_key(
        self, clusters: Clusters, login_info: tuple[str, int, str, str]
    ) -> None:
        """Should fail, say why, and save nothing when the given key is wrong."""
        host, port, _, _ = login_info
        given = PartialOptions(host=host, port=port, insecure=True, api_key="syk_no")
        user = Scripted()
        assert not connect.log_in(user.prompt, clusters, given)
        assert user.err.getvalue() == "Invalid credentials\n"
        assert clusters.get() is None

    @pytest.mark.usefixtures("before")
    def test_keeps_another_accounts_key(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should log in as a second account and keep the key the first one saved."""
        host, port, username, password = login_info
        assert connect.log_in(
            Scripted(host, port, username, password, "y").prompt, clusters
        )
        first = clusters.get()
        assert first is not None
        other_username = f"cli-{uuid4()}"
        other = create_user(client, other_username, "synnax-password", empty_role.key)
        assert connect.log_in(
            Scripted(host, port, other_username, "synnax-password", "y").prompt,
            clusters,
        )
        first_key = sy.auth.api_key_id(first.options.api_key)
        assert first_key in key_ids(client)
        client.users.delete(other.key)

    def test_ends_its_session(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should end the session it logged in with once the key is saved."""
        host, port, _, _ = login_info
        username = f"cli-{uuid4()}"
        user = create_user(client, username, "synnax-password", empty_role.key)
        subject = sy.user.resource_id(user.key)
        assert connect.log_in(
            Scripted(host, port, username, "synnax-password", "y").prompt, clusters
        )
        assert client.auth.sessions.retrieve([subject]) == []
        client.users.delete(user.key)

    def test_ends_its_session_when_save_fails(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        empty_role: sy.Role,
    ) -> None:
        """Should end the session it logged in with when the config write fails."""
        host, port, _, _ = login_info
        username = f"cli-{uuid4()}"
        user = create_user(client, username, "synnax-password", empty_role.key)
        subject = sy.user.resource_id(user.key)
        block_config_writes(clusters)
        assert not connect.log_in(
            Scripted(host, port, username, "synnax-password", "y").prompt, clusters
        )
        assert client.auth.sessions.retrieve([subject]) == []
        client.users.delete(user.key)

    def test_warns_when_the_old_key_stays(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        before: set[UUID],
        refusing_core: RefusingCore,
    ) -> None:
        """Should save the new key and say why the old one stays when the Core refuses
        to delete it.
        """
        _, _, username, password = login_info
        answers = (refusing_core.host, refusing_core.port, username, password, "y")
        assert connect.log_in(Scripted(*answers).prompt, clusters)
        first = clusters.get()
        assert first is not None
        refusing_core.refused.add("/auth/api-key/delete")
        user = Scripted(*answers)
        assert connect.log_in(user.prompt, clusters)
        assert user.err.getvalue() == (
            "Saved the new API key, but cannot delete the old one: refused\n"
        )
        second = clusters.get()
        assert second is not None
        assert key_ids(client) - before == {
            sy.auth.api_key_id(first.options.api_key),
            sy.auth.api_key_id(second.options.api_key),
        }

    @pytest.mark.usefixtures("before")
    def test_warns_when_its_session_stays(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
        refusing_core: RefusingCore,
    ) -> None:
        """Should save the key and say why the session stays when the Core refuses to
        end it.
        """
        _, _, username, password = login_info
        refusing_core.refused.add("/auth/session/delete")
        user = Scripted(refusing_core.host, refusing_core.port, username, password, "y")
        assert connect.log_in(user.prompt, clusters)
        assert user.err.getvalue() == (
            "Cannot end the login session, so it stays until it idles out: refused\n"
        )
        saved = clusters.get()
        assert saved is not None
        assert saved.options.api_key.startswith("syk_")

    def test_rejects_invalid_credentials(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
    ) -> None:
        """Should fail, say why, and save nothing when the password is wrong."""
        host, port, username, _ = login_info
        scripted = Scripted(host, port, username, "not-the-password", "y")
        assert not connect.log_in(scripted.prompt, clusters)
        assert scripted.err.getvalue() == "Invalid credentials\n"
        assert clusters.get() is None

    def test_names_the_tls_mismatch(
        self,
        clusters: Clusters,
        login_info: tuple[str, int, str, str],
    ) -> None:
        """Should say that the Core does not use TLS when TLS is on and the Core runs
        with --insecure.
        """
        host, port, username, password = login_info
        scripted = Scripted(host, port, username, password, "n", "")
        assert not connect.log_in(scripted.prompt, clusters)
        assert scripted.err.getvalue().splitlines()[-1] == (
            f"The Core at {host}:{port} does not use TLS. If it runs with --insecure, "
            "run `sy login` again with --insecure."
        )
        assert clusters.get() is None

    def test_keeps_password_when_save_fails(
        self,
        clusters: Clusters,
        keyring: MemoryKeyring,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        before: set[UUID],
    ) -> None:
        """Should keep the saved password and delete the new key when the config write
        fails.
        """
        host, port, username, password = login_info
        save_legacy_password(
            clusters,
            keyring,
            Options(host=host, port=port, username=username, password=password),
        )
        block_config_writes(clusters)
        scripted = Scripted(host, port, username, password, "y")
        assert not connect.log_in(scripted.prompt, clusters)
        assert scripted.err.getvalue().startswith("Cannot save the API key:")
        assert keyring.values == {("synnax", "default"): password}
        assert key_ids(client) == before

    def test_keeps_saved_key_when_cleanup_fails(
        self,
        tmp_path: Path,
        login_info: tuple[str, int, str, str],
        before: set[UUID],
    ) -> None:
        """Should keep the saved key on the Core when the old password cannot be
        deleted.
        """
        host, port, username, password = login_info
        keyring = UndeletableKeyring()
        clusters = Clusters(File(config_dir=tmp_path), keyring)
        save_legacy_password(
            clusters,
            keyring,
            Options(host=host, port=port, username=username, password=password),
        )
        scripted = Scripted(host, port, username, password, "y")
        assert connect.log_in(scripted.prompt, clusters)
        assert scripted.err.getvalue().startswith(
            "Saved the API key, but cannot delete the old login: locked"
        )
        saved = clusters.get()
        assert saved is not None
        assert saved.options.api_key.startswith("syk_")
        assert sy.auth.api_key_id(saved.options.api_key) not in before

    def test_fails_without_a_keychain(
        self,
        tmp_path: Path,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        before: set[UUID],
    ) -> None:
        """Should print one line that points to the environment variables, and delete
        the key it could not save.
        """
        host, port, username, password = login_info
        user = Scripted(host, port, username, password, "y")
        assert not connect.log_in(
            user.prompt, Clusters(File(config_dir=tmp_path), NoKeychain())
        )
        assert user.err.getvalue().strip() == KEYCHAIN_UNAVAILABLE_MSG
        assert key_ids(client) == before

    def test_fails_with_a_saved_login_and_no_keychain(
        self,
        tmp_path: Path,
        login_info: tuple[str, int, str, str],
        client: sy.Synnax,
        before: set[UUID],
    ) -> None:
        """Should name the saved Core, point to the environment variables, and make
        no key.
        """
        host, port, username, password = login_info
        config = File(config_dir=tmp_path)
        Clusters(config, MemoryKeyring()).set(
            Cluster(options=Options(host="core.lab", port=9090, api_key="syk_k"))
        )
        user = Scripted(host, port, username, password, "y")
        assert not connect.log_in(user.prompt, Clusters(config, NoKeychain()))
        assert user.err.getvalue().strip() == (
            "Cannot read the login saved for core.lab:9090. " + KEYCHAIN_UNAVAILABLE_MSG
        )
        assert key_ids(client) == before


@pytest.mark.cli
class TestDelete:
    def test_deletes_options_and_api_key(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should delete the saved options and their API key, and return the
        address."""
        clusters.set(Cluster(options=Options(host="h", port=1, api_key="syk_k")))
        assert clusters.delete() == "h:1"
        assert clusters.get() is None
        assert keyring.values == {}

    def test_keeps_other_clusters(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should leave the clusters saved under other keys."""
        opts = Options(host="other", port=2, api_key="syk_other")
        clusters.set(Cluster(options=Options(host="h", port=1, api_key="syk_k")))
        clusters.set(Cluster(options=opts), key="other")
        clusters.delete()
        got = clusters.get("other")
        assert got is not None
        assert got.options == opts

    def test_deletes_legacy_password(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should delete a password that an older CLI saved."""
        save_legacy_password(
            clusters, keyring, Options(host="h", port=1, username="u", password="p")
        )
        assert clusters.delete() == "h:1"
        assert clusters.get() is None
        assert keyring.values == {}

    def test_nothing_saved(self, tmp_path: Path) -> None:
        """Should return None without using the keychain when nothing is saved."""
        assert Clusters(File(config_dir=tmp_path), NoKeychain()).delete() is None

    def test_failed_write_keeps_api_key(
        self, clusters: Clusters, keyring: MemoryKeyring
    ) -> None:
        """Should put the API key back when the config file cannot be written."""
        opts = Options(host="h", port=1, api_key="syk_k")
        clusters.set(Cluster(options=opts))
        block_config_writes(clusters)
        with pytest.raises((IsADirectoryError, PermissionError)):
            clusters.delete()
        assert keyring.values == {("synnax.api_key", "default@h:1"): "syk_k"}
        got = clusters.get()
        assert got is not None
        assert got.options == opts

    def test_without_a_keychain(self, tmp_path: Path) -> None:
        """Should name the saved Core, tell the user to log out in a session with a
        keychain, and keep the saved options."""
        config = File(config_dir=tmp_path)
        Clusters(config, MemoryKeyring()).set(
            Cluster(options=Options(host="core.lab", port=9090, api_key="syk_k"))
        )
        with pytest.raises(ConfigurationError) as e:
            Clusters(config, NoKeychain()).delete()
        assert str(e.value) == (
            "Cannot delete the login saved for core.lab:9090. No OS keychain is "
            "available in this session. Run `sy logout` in a session that has one, "
            "such as a desktop session on this computer."
        )
        assert config.get("clusters.default") is not None

    def test_other_errors_propagate(self, tmp_path: Path) -> None:
        """Should leave a keychain error that is not about availability as it is."""
        config = File(config_dir=tmp_path)
        Clusters(config, MemoryKeyring()).set(
            Cluster(options=Options(host="h", port=1, api_key="syk_k"))
        )
        with pytest.raises(WinError):
            Clusters(config, NoLogonSessionKeyring(5)).delete()


def interrupt_config_writes(
    monkeypatch: pytest.MonkeyPatch, clusters: Clusters
) -> None:
    def interrupt(key: str, value: object) -> None:
        raise KeyboardInterrupt

    monkeypatch.setattr(clusters.internal, "set", interrupt)


@pytest.mark.cli
class TestInterruptedWrite:
    def test_set_keeps_old_key(
        self,
        clusters: Clusters,
        keyring: MemoryKeyring,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should put back the old key when Ctrl+C stops the config write of a
        login."""
        clusters.set(Cluster(options=Options(host="h", port=1, api_key="old")))
        interrupt_config_writes(monkeypatch, clusters)
        with pytest.raises(KeyboardInterrupt):
            clusters.set(Cluster(options=Options(host="h", port=1, api_key="new")))
        assert keyring.values == {("synnax.api_key", "default@h:1"): "old"}

    def test_set_deletes_new_key(
        self,
        clusters: Clusters,
        keyring: MemoryKeyring,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should delete the new key when Ctrl+C stops the config write of a first
        login."""
        interrupt_config_writes(monkeypatch, clusters)
        with pytest.raises(KeyboardInterrupt):
            clusters.set(Cluster(options=Options(host="h", port=1, api_key="new")))
        assert keyring.values == {}

    def test_delete_keeps_key(
        self,
        clusters: Clusters,
        keyring: MemoryKeyring,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should put the key back when Ctrl+C stops the config write of a
        logout."""
        opts = Options(host="h", port=1, api_key="syk_k")
        clusters.set(Cluster(options=opts))
        interrupt_config_writes(monkeypatch, clusters)
        with pytest.raises(KeyboardInterrupt):
            clusters.delete()
        assert keyring.values == {("synnax.api_key", "default@h:1"): "syk_k"}
        got = clusters.get()
        assert got is not None
        assert got.options == opts
