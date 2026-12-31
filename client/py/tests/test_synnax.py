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
import threading
from collections.abc import Iterator
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, override

import pytest
import trustme

import freighter
import synnax as sy
from synnax import config
from synnax.config import Cluster, Clusters, File, config_dirs
from synnax.options import Options
from tests.memory_keyring import MemoryKeyring


class TestSubClients:
    def test_same_instance(self, fresh_client: sy.Synnax) -> None:
        """Should return the same sub-client on each access."""
        assert fresh_client.tasks is fresh_client.tasks

    def test_concurrent_first_access(self, fresh_client: sy.Synnax) -> None:
        """Should give every thread the same sub-client when threads race to build
        it.
        """
        count = 16
        barrier = threading.Barrier(count)
        got: list[object] = [None] * count

        def access(i: int) -> None:
            barrier.wait()
            got[i] = fresh_client.ranges

        threads = [threading.Thread(target=access, args=(i,)) for i in range(count)]
        for t in threads:
            t.start()
        for t in threads:
            t.join()
        assert all(c is got[0] for c in got)

    @pytest.mark.skipif(
        sys.version_info < (3, 15), reason="lazy imports need Python 3.15"
    )
    def test_unused_modules_stay_unloaded(
        self, login_info: tuple[str, int, str, str]
    ) -> None:
        """Should not load the module of a sub-client that the script never uses."""
        host, port, username, password = login_info
        script = (
            "import sys, synnax as sy\n"
            f"c = sy.Synnax(host={host!r}, port={port}, username={username!r}, "
            f"password={password!r}, insecure=True)\n"
            "loaded = [m for m in ('synnax.schematic', 'synnax.ni') "
            "if m in sys.modules]\n"
            "c.close()\n"
            "print(loaded)\n"
        )
        result = subprocess.run(
            [sys.executable, "-c", script],
            capture_output=True,
            text=True,
            timeout=60,
        )
        assert result.returncode == 0, result.stderr
        assert result.stdout.strip() == "[]"


@pytest.fixture
def ca_cert(tmp_path: Path) -> Path:
    """Writes a CA certificate and returns its path."""
    path = tmp_path / "ca.crt"
    trustme.CA().cert_pem.write_to_path(str(path))
    return path


@pytest.fixture
def tls_core() -> Iterator[tuple[str, int]]:
    """Answers each plain HTTP request as a Core with TLS does: with a redirect to HTTPS
    on the same port, where no TLS handshake succeeds."""

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            self.rfile.read(int(self.headers["Content-Length"]))
            self.send_response(301)
            host, port = server.server_address[:2]
            self.send_header("Location", f"https://{host!s}:{port}{self.path}")
            self.send_header("Content-Length", "0")
            self.end_headers()

        @override
        def log_message(self, format: str, *args: object) -> None:
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, args=(0.01,), daemon=True)
    thread.start()
    yield "127.0.0.1", int(server.server_address[1])
    server.shutdown()
    server.server_close()
    thread.join(10)


class TestRequiresTLS:
    """Specs that need no Core."""

    @pytest.fixture(autouse=True)
    def clear_env(self, monkeypatch: pytest.MonkeyPatch) -> None:
        for name in [n for n in os.environ if n.startswith("SYNNAX_")]:
            monkeypatch.delenv(name)

    def _fix(self, core: tuple[str, int], **kwargs: Any) -> str:
        with pytest.raises(sy.RequiresTLS) as e:
            sy.Synnax(**{"max_retries": 0, **kwargs})
        host, port = core
        prefix = f"The Core at {host}:{port} uses TLS. To connect with TLS, "
        suffix = (
            ". If this computer does not trust the certificate of the Core, also give "
            "its CA certificate."
        )
        assert str(e.value).startswith(prefix)
        assert str(e.value).endswith(suffix)
        return str(e.value).removeprefix(prefix).removesuffix(suffix)

    @pytest.mark.parametrize("max_retries", [0, 3])
    def test_argument(self, tls_core: tuple[str, int], max_retries: int) -> None:
        """Should name insecure, with and without retries, when it turned TLS off."""
        host, port = tls_core
        fix = self._fix(
            tls_core,
            host=host,
            port=port,
            api_key="syk_k",
            insecure=True,
            max_retries=max_retries,
        )
        assert fix == "leave insecure out"

    def test_deprecated_argument(self, tls_core: tuple[str, int]) -> None:
        """Should name secure when it turned TLS off."""
        host, port = tls_core
        with pytest.warns(DeprecationWarning, match="secure and SYNNAX_SECURE"):
            fix = self._fix(
                tls_core, host=host, port=port, api_key="syk_k", secure=False
            )
        assert fix == "leave secure out"

    def test_environment(
        self, tls_core: tuple[str, int], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should name the variable that turned TLS off."""
        host, port = tls_core
        monkeypatch.setenv("SYNNAX_SECURE", "false")
        with pytest.warns(DeprecationWarning, match="secure and SYNNAX_SECURE"):
            fix = self._fix(tls_core, host=host, port=port, api_key="syk_k")
        assert fix == "unset SYNNAX_SECURE"
        monkeypatch.setenv("SYNNAX_CLIENT_INSECURE", "true")
        fix = self._fix(tls_core, host=host, port=port, api_key="syk_k")
        assert fix == "unset SYNNAX_CLIENT_INSECURE"

    def test_saved_login(
        self,
        tls_core: tuple[str, int],
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should suggest sy login when a saved login turned TLS off."""
        host, port = tls_core
        clusters = Clusters(File(config_dir=tmp_path), MemoryKeyring())
        options = Options(host=host, port=port, api_key="syk_k", insecure=True)
        clusters.set(Cluster(options=options))
        monkeypatch.setattr(config, "default_clusters", lambda: clusters)
        assert self._fix(tls_core) == "run `sy login` again without --insecure"


class TestTLS:
    def test_exports_no_tls(self) -> None:
        """Should export the NoTLS of freighter."""
        assert sy.NoTLS is freighter.NoTLS

    @pytest.fixture(autouse=True)
    def clear_env(self, monkeypatch: pytest.MonkeyPatch) -> None:
        for name in [n for n in os.environ if n.startswith("SYNNAX_")]:
            monkeypatch.delenv(name)

    def _fix(self, core: tuple[str, int], **kwargs: Any) -> str:
        with pytest.raises(sy.NoTLS) as e:
            sy.Synnax(max_retries=0, **kwargs)
        host, port = core
        prefix = (
            f"The Core at {host}:{port} does not use TLS. If it runs with --insecure, "
        )
        assert str(e.value).startswith(prefix)
        return str(e.value).removeprefix(prefix)

    def test_insecure_core(self, login_info: tuple[str, int, str, str]) -> None:
        """Should name both fixes when no source sets TLS."""
        host, port, username, password = login_info
        assert self._fix(
            (host, port), host=host, port=port, username=username, password=password
        ) == ("set insecure=True or SYNNAX_CLIENT_INSECURE=true.")

    def test_arguments(
        self, login_info: tuple[str, int, str, str], ca_cert: Path
    ) -> None:
        """Should name the arguments when they set TLS."""
        host, port, username, password = login_info
        creds: dict[str, Any] = {
            "host": host,
            "port": port,
            "username": username,
            "password": password,
        }
        assert self._fix((host, port), insecure=False, **creds) == "pass insecure=True."
        assert (
            self._fix((host, port), ca_cert=str(ca_cert), **creds)
            == "pass insecure=True and remove ca_cert."
        )
        with pytest.warns(DeprecationWarning, match="secure and SYNNAX_SECURE"):
            fix = self._fix((host, port), secure=True, ca_cert=str(ca_cert), **creds)
        assert fix == "pass insecure=True in place of secure and remove ca_cert."
        with pytest.warns(DeprecationWarning, match="secure and SYNNAX_SECURE"):
            fix = self._fix((host, port), secure=True, **creds)
        assert fix == "pass insecure=True in place of secure."

    def test_environment(
        self,
        login_info: tuple[str, int, str, str],
        ca_cert: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should name the variables when they set TLS."""
        host, port, username, password = login_info
        creds: dict[str, Any] = {
            "host": host,
            "port": port,
            "username": username,
            "password": password,
        }
        monkeypatch.setenv("SYNNAX_CLIENT_INSECURE", "false")
        assert self._fix((host, port), **creds) == "set SYNNAX_CLIENT_INSECURE=true."
        monkeypatch.setenv("SYNNAX_CLIENT_CA_CERT", str(ca_cert))
        assert self._fix((host, port), **creds) == (
            "set SYNNAX_CLIENT_INSECURE=true and unset SYNNAX_CLIENT_CA_CERT."
        )
        monkeypatch.delenv("SYNNAX_CLIENT_CA_CERT")
        monkeypatch.delenv("SYNNAX_CLIENT_INSECURE")
        monkeypatch.setenv("SYNNAX_CA_CERT", str(ca_cert))
        with pytest.warns(DeprecationWarning, match="SYNNAX_CA_CERT"):
            fix = self._fix((host, port), **creds)
        assert fix == "set SYNNAX_CLIENT_INSECURE=true."
        monkeypatch.delenv("SYNNAX_CA_CERT")
        monkeypatch.setenv("SYNNAX_SECURE", "true")
        with pytest.warns(DeprecationWarning, match="secure and SYNNAX_SECURE"):
            fix = self._fix((host, port), **creds)
        assert fix == "set SYNNAX_CLIENT_INSECURE=true in place of SYNNAX_SECURE."

    def test_saved_login(
        self,
        login_info: tuple[str, int, str, str],
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should suggest sy login when a saved login sets TLS."""
        host, port, _, _ = login_info
        clusters = Clusters(File(config_dir=tmp_path), MemoryKeyring())
        clusters.set(Cluster(options=Options(host=host, port=port, api_key="unused")))
        monkeypatch.setattr(config, "default_clusters", lambda: clusters)
        assert self._fix((host, port)) == ("run `sy login` again with --insecure.")

    def test_synnax_desktop(
        self,
        login_info: tuple[str, int, str, str],
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Should suggest a restart of Synnax Desktop when its file sets TLS."""
        host, port, _, _ = login_info
        for k, v in {
            "HOME": str(tmp_path),
            "USERPROFILE": str(tmp_path),
            "LOCALAPPDATA": str(tmp_path / "AppData" / "Local"),
            "XDG_CONFIG_HOME": str(tmp_path / ".config"),
        }.items():
            monkeypatch.setenv(k, v)
        path = config_dirs(local=True)[0] / "desktop.json"
        path.parent.mkdir(parents=True)
        path.write_text(json.dumps({"host": host, "port": port, "secure": True}))
        empty = Clusters(File(config_dir=tmp_path / "logins"), MemoryKeyring())
        monkeypatch.setattr(config, "default_clusters", lambda: empty)
        monkeypatch.setattr(
            config,
            "load_desktop_options",
            lambda *_: Options(host=host, port=port, api_key="unused"),
        )
        assert self._fix((host, port)) == (
            "restart Synnax Desktop, which saves the options of its Core again."
        )
