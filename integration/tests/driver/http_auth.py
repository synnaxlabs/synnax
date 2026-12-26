#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""HTTP auth integration tests.

Each test sends a connection test to the scan task of the Driver, as the Console does
before it saves a server. The Driver reads the auth secret of the server only through
a grant.
"""

from uuid import UUID

from examples.http_sim import HTTPSim

import synnax as sy
from synnax import rack
from tests.driver.simulator_case import SimulatorCase
from x import net

TEST_CONNECTION = "test_connection"
TIMEOUT = 15 * sy.TimeSpan.SECOND
NO_GRANT = (
    "The command sends a server with a secret or a client certificate, so it must "
    "carry a grant."
)


class HTTPAuthSecrets(SimulatorCase):
    """Verify that a connection test sends the auth that its secrets hold.

    Tests (run sequentially):
        1. Granted bearer token - the server accepts the token.
        2. Granted API key header - the server accepts the key.
        3. Basic auth with no password - the Driver sends it with no grant.
        4. No auth - the server rejects the request.
        5. Bearer token without a grant - the Driver refuses the command.
    """

    sim_classes = [HTTPSim]

    def setup(self) -> None:
        super().setup()
        self.rack = self.client.racks.retrieve(name=self.rack_name)
        self.scan = self.client.tasks.retrieve(
            type="http_scan", rack=self.rack.key, one=True
        )
        self.secrets: list[UUID] = []

    def run(self) -> None:
        self.test_granted_bearer_token()
        self.test_granted_api_key_header()
        self.test_basic_with_no_password()
        self.test_no_auth()
        self.test_bearer_token_without_grant()

    def teardown(self) -> None:
        try:
            super().teardown()
        finally:
            with self._try_to("delete test secrets"):
                self.client.secrets.delete(self.secrets)

    def test_granted_bearer_token(self) -> None:
        self.log("Testing: Granted bearer token")
        token = self._secret("test-token")
        status = self._send(
            "/auth/bearer", sy.http.auth.BearerAuth(token=token), [token]
        )
        self._expect_connected(status)

    def test_granted_api_key_header(self) -> None:
        self.log("Testing: Granted API key header")
        key = self._secret("test-api-key")
        auth = sy.http.auth.APIKeyHeaderAuth(key=key, header="X-API-Key")
        self._expect_connected(self._send("/auth/api-key", auth, [key]))

    def test_basic_with_no_password(self) -> None:
        self.log("Testing: Basic auth with no password")
        auth = sy.http.auth.BasicAuth(username="admin")
        self._expect_connected(self._send("/auth/basic", auth, []))

    def test_no_auth(self) -> None:
        self.log("Testing: No auth")
        status = self._send("/auth/bearer", sy.http.auth.NoneAuth(), [])
        if status.variant != "error" or status.message != "Health check failed":
            self.fail(f"request should fail, got {status.variant}: {status.message}")

    def test_bearer_token_without_grant(self) -> None:
        self.log("Testing: Bearer token without a grant")
        token = self._secret("test-token")
        status = self._send("/auth/bearer", sy.http.auth.BearerAuth(token=token), [])
        if status.variant != "error" or status.description != NO_GRANT:
            self.fail(f"command should be refused, got {status.description!r}")

    def _expect_connected(self, status: sy.task.Status) -> None:
        if status.variant != "success":
            self.fail(f"connection failed: {status.message}: {status.description}")

    def _secret(self, value: str) -> UUID:
        """Returns the key of a new stored secret that holds value."""
        s = self.client.secrets.create(
            name=f"HTTP auth test {sy.Timestamp.now()}", value=value
        )
        self.secrets.append(s.key)
        return s.key

    def _send(
        self, path: str, auth: sy.http.auth.Auth, secrets: list[UUID]
    ) -> sy.task.Status:
        """Sends a connection test of a server of the simulator whose health check
        sends GET path with auth. With secrets, the command carries a grant of them."""
        server = sy.http.server.Server(
            name="HTTP auth test",
            rack=self.rack.key,
            address=net.Address(host=HTTPSim.host, port=HTTPSim.port),
            transport=sy.tls.PlaintextTransport(),
            timeout=5 * sy.TimeSpan.SECOND,
            auth=auth,
            health_check=sy.http.server.HealthCheck(path=path),
        )
        args: dict[str, object] = {
            "server": server.model_dump(mode="json", exclude_none=True)
        }
        if secrets:
            grant = self.client.secrets.grant(
                rack.resource_id(self.rack.key),
                secrets,
                task=self.scan.key,
                type_=TEST_CONNECTION,
                args=args,
            )
            args = {"grant": str(grant)}
        return self.scan.execute_command_sync(
            TEST_CONNECTION, args=args, timeout=TIMEOUT
        )
