#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
import threading
from collections.abc import Iterator
from datetime import date, timedelta
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from typing import Any

import pytest

from security_osv import (
    ACCEPTED,
    CONSOLE_OPENSSL,
    FIPS,
    OPEN62541,
    affecting,
    main,
    queries,
    query_osv,
    sarif,
    tag,
)

MODULE = """
bazel_dep(name = "cpp-httplib", version = "0.46.0")
bazel_dep(
    name = "curl",
    version = "8.22.0",
)
bazel_dep(name = "grpc", version = "1.84.0")
bazel_dep(name = "openssl", version = "3.5.10.bcr.1")
bazel_dep(name = "rules_cc", version = "0.2.26")

WASMTIME_VERSION = "50.0.3"
"""

FIPS_BZL = """load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

VERSION = "3.5.9"
"""

CONSOLE = 'const VERSION: &str = "3.5.10";'

GITLINKS = """100644 aaaa 0\tMODULE.bazel
160000 b1e4008bc4611a422a86704a60c29d390fa486a5 0\tvendor/open62541/open62541
"""


TODAY = date(2027, 1, 1)


class OSV:
    """A local OSV that answers every query with one vulnerability."""

    def __init__(self) -> None:
        self.queries: list[dict[str, Any]] = []
        received = self.queries

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                length = int(self.headers["Content-Length"])
                received.append(json.loads(self.rfile.read(length)))
                body = json.dumps({"vulns": [{"id": "X-1", "summary": "Bad"}]})
                self.send_response(200)
                self.end_headers()
                self.wfile.write(body.encode())

            def log_message(self, *_: Any) -> None:
                pass

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_port}"


@pytest.fixture
def osv() -> Iterator[OSV]:
    server = OSV()
    thread = threading.Thread(target=server.server.serve_forever)
    thread.start()
    yield server
    server.server.shutdown()
    thread.join()
    server.server.server_close()


class TestTag:
    """Tests for naming the upstream tag of a Bazel module version."""

    def test_should_drop_the_registry_suffix(self) -> None:
        """Should strip the .bcr.N suffix the Bazel registry adds."""
        assert tag("grpc", "1.84.0.bcr.1") == "v1.84.0"

    def test_should_write_curl_versions_with_underscores(self) -> None:
        """Should match curl's tag form."""
        assert tag("curl", "8.22.0") == "curl-8_22_0"


class TestQueries:
    """Tests for choosing the dependencies to check."""

    def test_should_check_known_modules_and_submodules(self) -> None:
        """Should skip Bazel modules OSV has no Git data for, and plain files."""
        found = queries(MODULE, FIPS_BZL, CONSOLE, GITLINKS)
        assert [dependency for _, dependency, _ in found] == [
            "cpp-httplib 0.46.0",
            "curl 8.22.0",
            "grpc 1.84.0",
            "openssl 3.5.10.bcr.1",
            "wasmtime 50.0.3",
            "openssl-fips 3.5.9",
            "openssl 3.5.10",
            "vendor/open62541/open62541 b1e4008bc461",
        ]
        curl = {"name": "https://github.com/curl/curl.git", "ecosystem": "GIT"}
        assert found[1][2] == {"package": curl, "version": "curl-8_22_0"}
        openssl = {"name": "https://github.com/openssl/openssl.git", "ecosystem": "GIT"}
        assert found[3][2] == {"package": openssl, "version": "openssl-3.5.10"}
        crate = {"name": "wasmtime", "ecosystem": "crates.io"}
        assert found[4][2] == {"package": crate, "version": "50.0.3"}
        assert found[5][0] == FIPS
        assert found[5][2] == {"package": openssl, "version": "openssl-3.5.9"}
        assert found[6][0] == CONSOLE_OPENSSL
        assert found[6][2] == {"package": openssl, "version": "openssl-3.5.10"}
        assert found[7][2] == {"commit": "b1e4008bc4611a422a86704a60c29d390fa486a5"}

    def test_should_reject_a_module_it_cannot_find(self) -> None:
        """Should fail when a checked Bazel module has no readable version."""
        with pytest.raises(ValueError, match="no version for grpc"):
            queries(MODULE.replace('"grpc"', '"grpc_old"'), FIPS_BZL, CONSOLE, GITLINKS)

    def test_should_reject_a_module_without_openssl(self) -> None:
        """Should fail when MODULE.bazel does not name the OpenSSL version."""
        with pytest.raises(ValueError, match="no version for openssl"):
            queries(
                MODULE.replace('"openssl"', '"openssl_old"'),
                FIPS_BZL,
                CONSOLE,
                GITLINKS,
            )

    def test_should_reject_a_module_without_a_wasmtime_version(self) -> None:
        """Should fail when MODULE.bazel does not pin the prebuilt wasmtime."""
        with pytest.raises(ValueError, match="no WASMTIME_VERSION"):
            queries(
                MODULE.replace("WASMTIME_VERSION", "VERSION"),
                FIPS_BZL,
                CONSOLE,
                GITLINKS,
            )

    def test_should_reject_a_pin_without_a_fips_version(self) -> None:
        """Should fail when the pin of the FIPS module names no version."""
        with pytest.raises(ValueError, match="no VERSION"):
            queries(MODULE, 'OPENSSL_VERSION = "3.5.9"', CONSOLE, GITLINKS)

    def test_should_read_the_pinned_fips_version_of_the_repository(self) -> None:
        """Should check the version that the Synnax programs hold."""
        pin = (Path(__file__).parents[3] / FIPS).read_text()
        found = queries(MODULE, pin, CONSOLE, GITLINKS)[5]
        version = found[1].removeprefix("openssl-fips ")
        assert found[2]["version"] == f"openssl-{version}"
        assert f'VERSION = "{version}"' in pin

    def test_should_reject_a_console_without_an_openssl_version(self) -> None:
        """Should fail when the Console's OpenSSL crate names no version."""
        with pytest.raises(ValueError, match=r"openssl-src/src/lib\.rs has no VERSION"):
            queries(MODULE, FIPS_BZL, "", GITLINKS)

    def test_should_read_the_openssl_version_of_the_console(self) -> None:
        """Should check the version that the Console builds, by its real pin."""
        pin = (Path(__file__).parents[3] / CONSOLE_OPENSSL).read_text()
        found = queries(MODULE, FIPS_BZL, pin, GITLINKS)[6]
        version = found[1].removeprefix("openssl ")
        assert found[2]["version"] == f"openssl-{version}"
        cargo = (Path(__file__).parents[3] / CONSOLE_OPENSSL).parents[1] / "Cargo.toml"
        assert f'+{version}"' in cargo.read_text()


class TestAffecting:
    """Tests for leaving out vulnerabilities that cannot affect what ships."""

    def test_should_leave_out_only_the_listed_ones(self) -> None:
        """Should keep one that nobody has checked yet."""
        kept = [{"id": "X-1"}]
        assert affecting(FIPS, [{"id": "CVE-2026-124709"}, *kept], TODAY) == kept

    def test_should_keep_them_for_other_dependencies(self) -> None:
        """Should report a listed one for the OpenSSL that the Driver links."""
        vulns = [{"id": "CVE-2026-124709"}]
        assert affecting("MODULE.bazel", vulns, TODAY) == vulns

    def test_should_leave_out_the_listed_ones_of_a_submodule(self) -> None:
        """Should match the path that the submodule query reports."""
        path = queries(MODULE, FIPS_BZL, CONSOLE, GITLINKS)[-1][0]
        assert path == OPEN62541
        kept = [{"id": "X-1"}]
        assert affecting(path, [{"id": "CVE-2026-155822"}, *kept], TODAY) == kept

    def test_should_not_share_a_list_between_dependencies(self) -> None:
        """Should report an OpenSSL one that is listed for the FIPS module only."""
        vulns = [{"id": "CVE-2026-124709"}]
        assert affecting(OPEN62541, vulns, TODAY) == vulns

    @pytest.mark.parametrize(
        ("path", "vuln"), [(p, v) for p, vulns in ACCEPTED.items() for v in vulns]
    )
    def test_should_report_an_accepted_one_after_its_date(
        self, path: str, vuln: str
    ) -> None:
        """Should leave it out up to the last day, and only for its dependency."""
        until = ACCEPTED[path][vuln].until
        vulns = [{"id": vuln}]
        assert affecting(path, vulns, until) == []
        assert affecting(path, vulns, until + timedelta(days=1)) == vulns
        assert affecting(OPEN62541, vulns, until) == vulns

    def test_should_accept_only_what_the_scan_checks(self) -> None:
        """Should fail on an entry whose location no query reports."""
        checked = {path for path, _, _ in queries(MODULE, FIPS_BZL, CONSOLE, GITLINKS)}
        assert ACCEPTED.keys() <= checked


class TestSarif:
    """Tests for writing the vulnerabilities as SARIF."""

    def test_should_write_one_error_per_vulnerability(self) -> None:
        """Should name the dependency in each message."""
        log = sarif(
            [("MODULE.bazel", "curl 8.22.0", [{"id": "X-1", "summary": "Bad"}])]
        )
        assert log["runs"][0]["results"] == [
            {
                "ruleId": "X-1",
                "level": "error",
                "message": {"text": "curl 8.22.0: Bad"},
                "locations": [
                    {"physicalLocation": {"artifactLocation": {"uri": "MODULE.bazel"}}}
                ],
            }
        ]


class TestQueryOsv:
    """Tests for querying OSV."""

    def test_should_send_the_query_and_return_the_vulnerabilities(
        self, osv: OSV
    ) -> None:
        """Should post the query as JSON and read the vulns field."""
        assert query_osv({"commit": "abc"}, osv.url) == [
            {"id": "X-1", "summary": "Bad"}
        ]
        assert osv.queries == [{"commit": "abc"}]


class TestMain:
    """Tests for checking a repository."""

    def test_should_print_the_vulnerabilities_as_sarif(
        self,
        osv: OSV,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should check each Bazel module in MODULE.bazel."""
        (tmp_path / "MODULE.bazel").write_text(MODULE)
        (tmp_path / FIPS).parent.mkdir(parents=True)
        (tmp_path / FIPS).write_text(FIPS_BZL)
        (tmp_path / CONSOLE_OPENSSL).parent.mkdir(parents=True)
        (tmp_path / CONSOLE_OPENSSL).write_text(CONSOLE)
        subprocess.run(["git", "init", "-q"], cwd=tmp_path, check=True)
        subprocess.run(["git", "add", "MODULE.bazel"], cwd=tmp_path, check=True)
        monkeypatch.chdir(tmp_path)
        assert main(osv.url) == 0
        results = json.loads(capsys.readouterr().out)["runs"][0]["results"]
        assert [r["message"]["text"] for r in results] == [
            "cpp-httplib 0.46.0: Bad",
            "curl 8.22.0: Bad",
            "grpc 1.84.0: Bad",
            "openssl 3.5.10.bcr.1: Bad",
            "wasmtime 50.0.3: Bad",
            "openssl-fips 3.5.9: Bad",
            "openssl 3.5.10: Bad",
        ]
