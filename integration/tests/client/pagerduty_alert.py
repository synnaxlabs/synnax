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
import os
import ssl
import urllib.error
import urllib.parse
import urllib.request
import uuid
from typing import Any

import truststore
from pydantic import BaseModel

import synnax as sy
from framework.test_case import TestCase
from framework.utils import hold
from synnax import secret
from x import random_name

ROUTING_KEY = os.environ.get("PAGERDUTY_ROUTING_KEY")
API_KEY = os.environ.get("PAGERDUTY_API_KEY")


class _Incident(BaseModel):
    """The fields of a PagerDuty incident that the test reads."""

    id: str
    title: str = ""
    incident_key: str | None = None
    status: str = ""


class _IncidentPage(BaseModel):
    incidents: list[_Incident]
    more: bool = False


class _IncidentResponse(BaseModel):
    incident: _Incident


class _Event(BaseModel):
    dedup_key: str


_SSL = truststore.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
_RETRIES = 3
_MAX_RETRY_AFTER = 10.0


def _send(req: urllib.request.Request) -> Any:
    with urllib.request.urlopen(req, timeout=10, context=_SSL) as res:
        return json.load(res)


def _request(
    url: str,
    *,
    body: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
) -> Any:
    """Sends a request and retries on a 429, a 5xx, or a connection or read error."""
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(url, data=data, headers=headers or {})
    if data is not None:
        req.add_header("Content-Type", "application/json")
    for attempt in range(_RETRIES):
        delay = 0.5 * 2**attempt
        try:
            return _send(req)
        except urllib.error.HTTPError as e:
            if e.code != 429 and e.code < 500:
                raise
            retry_after = e.headers.get("Retry-After", "")
            if e.code == 429 and retry_after.isdigit():
                delay = min(float(retry_after), _MAX_RETRY_AFTER)
        # URLError, timeouts, and resets are OSErrors. A cut-off body is an
        # HTTPException.
        except (OSError, http.client.HTTPException):
            pass
        hold(delay, reason="PagerDuty asks clients to back off before a retry")
    return _send(req)


class _PagerDuty:
    """Calls the PagerDuty Events API v2 and the REST API v2."""

    def __init__(self, routing_key: str, api_key: str) -> None:
        self.routing_key = routing_key
        self.headers = {
            "Accept": "application/vnd.pagerduty+json;version=2",
            "Authorization": f"Token token={api_key}",
        }

    def _event(self, action: str, **fields: Any) -> str:
        body = {"routing_key": self.routing_key, "event_action": action, **fields}
        res = _request("https://events.pagerduty.com/v2/enqueue", body=body)
        return _Event.model_validate(res).dedup_key

    def trigger(self, summary: str, source: str) -> str:
        """Triggers a critical event and returns its dedup key."""
        payload = {"summary": summary, "source": source, "severity": "critical"}
        # A fixed key makes a retry of an accepted trigger reuse the same incident.
        return self._event("trigger", dedup_key=uuid.uuid4().hex, payload=payload)

    def resolve(self, dedup_key: str) -> None:
        self._event("resolve", dedup_key=dedup_key)

    def triggered_incidents(self) -> list[_Incident]:
        incidents: list[_Incident] = []
        more = True
        while more:
            query = urllib.parse.urlencode(
                {"statuses[]": "triggered", "limit": 100, "offset": len(incidents)}
            )
            page = _IncidentPage.model_validate(
                _request(
                    f"https://api.pagerduty.com/incidents?{query}",
                    headers=self.headers,
                )
            )
            incidents += page.incidents
            more = page.more and len(page.incidents) > 0
        return incidents

    def incident(self, id: str) -> _Incident:
        res = _request(
            f"https://api.pagerduty.com/incidents/{id}", headers=self.headers
        )
        return _IncidentResponse.model_validate(res).incident


class PagerDutyAlert(TestCase):
    """Integration test that configures a PagerDuty alert task, triggers an incident
    via a Synnax status change, and verifies the incident was created in PagerDuty."""

    routing_key: str
    pagerduty: _PagerDuty

    def setup(self) -> None:
        self.set_manual_timeout(60)
        self.suffix = random_name()
        self.status_key = f"test-pd-status-{self.suffix}"
        if ROUTING_KEY is None:
            raise RuntimeError("PAGERDUTY_ROUTING_KEY must be set")
        if API_KEY is None:
            raise RuntimeError("PAGERDUTY_API_KEY must be set")
        self.routing_key = ROUTING_KEY
        self.pagerduty = _PagerDuty(self.routing_key, API_KEY)
        self.open_alert_key: str | None = None
        self.task_key: sy.task.Key | None = None
        self.secret_key: secret.Key | None = None
        super().setup()

    def run(self) -> None:
        client = self.client

        # 1. Verify PagerDuty Events API connectivity
        self.log("Verifying PagerDuty Events API connectivity...")
        connectivity_key = self.pagerduty.trigger(
            f"Connectivity check {self.suffix}",
            "integration-test",
        )
        self.pagerduty.resolve(connectivity_key)
        self.log("PagerDuty Events API connectivity verified")

        # 2. Create a status in Synnax
        self.log(f"Creating status: {self.status_key}")
        client.statuses.set(
            sy.Status(
                key=self.status_key,
                name=f"Test PD Status {self.suffix}",
                variant="success",
                message="All systems operational",
            )
        )

        # 3. Find the Go driver rack (where PagerDuty factory runs)
        self.log("Finding Go driver rack...")
        go_rack = client.racks.retrieve(name="Node 1")
        self.log(f"Using Go driver rack: key={go_rack.key}, name={go_rack.name}")

        # 4. Store the routing key as a secret, then create the PagerDuty alert
        # task on the Go driver rack. We stream sy_status_set to wait for the
        # factory's configuration acknowledgment instead of sleeping.
        name = f"PD Integration Test {self.suffix}"
        self.secret_key = client.secrets.create(
            name=f"{name} routing key", value=self.routing_key
        ).key
        self.log("Creating PagerDuty alert task...")
        streamer = client.open_streamer(["sy_status_set"])
        created = client.tasks.create(
            rack=go_rack.key,
            name=name,
            type="pagerduty_alert",
            config=sy.pagerduty.TaskConfig(
                routing_key=self.secret_key,
                auto_start=True,
                alerts=[
                    sy.pagerduty.Alert(
                        status=self.status_key,
                        errors_critical=True,
                        component="integration-test",
                        group="ci",
                        class_="test_alert",
                    ),
                ],
            ),
        )
        self.task_key = created.key
        self.log(f"Alert task created: key={created.key}")

        # Deploy the saved config: tasks only reach the Driver on start.
        created.execute_command("start")

        # Wait for the Core's Driver to configure and start the task
        task_owner = {"type": "task", "key": str(created.key)}
        timer = sy.Timer()
        configured = False
        while timer.elapsed() < 10 * sy.TimeSpan.SECOND:
            frame = streamer.read(timeout=1)
            if frame is None or "sy_status_set" not in frame:
                continue
            for val in frame["sy_status_set"]:
                if (
                    isinstance(val, dict)
                    and val.get("owner") == task_owner
                    and val.get("variant") == "success"
                ):
                    self.log(f"Task acknowledged: {val.get('message')}")
                    configured = True
                    break
            if configured:
                break
        streamer.close()
        if not configured:
            self.fail("Timed out waiting for Go driver to configure the task")

        # 5. Trigger an alert by setting the status to error
        self.open_alert_key = self.status_key
        error_message = f"Integration test error {self.suffix}"
        self.log(f"Setting status to ERROR: {error_message}")
        client.statuses.set(
            sy.Status(
                key=self.status_key,
                name=f"Test PD Status {self.suffix}",
                variant="error",
                message=error_message,
                description="Test incident from the integration test framework.",
            )
        )

        # 6. Poll PagerDuty for the incident (up to 10s, checking every 2s)
        self.log("Polling PagerDuty for triggered incident...")

        def find_triggered_incidents() -> list[_Incident] | None:
            incidents = self.pagerduty.triggered_incidents()
            found = [
                inc
                for inc in incidents
                if error_message in inc.title
                or self.status_key in (inc.incident_key or "")
            ]
            return found or None

        matching = sy.poll(
            find_triggered_incidents,
            timeout=10 * sy.TimeSpan.SECOND,
            interval=2 * sy.TimeSpan.SECOND,
        )
        if matching is None:
            self.fail(
                f"Expected to find a PagerDuty incident for '{self.status_key}', "
                f"but none was found after 10s."
            )
        self.log(f"Found {len(matching)} matching incident(s) in PagerDuty")

        # 7. Resolve the status and verify PagerDuty resolves the incident
        self.log("Setting status to SUCCESS to resolve the incident...")
        client.statuses.set(
            sy.Status(
                key=self.status_key,
                name=f"Test PD Status {self.suffix}",
                variant="success",
                message="All systems operational again",
            )
        )

        self.log("Polling PagerDuty for incident resolution...")
        incident_id = matching[0].id

        def check_resolved() -> bool | None:
            incident = self.pagerduty.incident(incident_id)
            return True if incident.status == "resolved" else None

        resolved = sy.poll(
            check_resolved,
            timeout=10 * sy.TimeSpan.SECOND,
            interval=2 * sy.TimeSpan.SECOND,
        )

        if resolved is None:
            self.log("Warning: incident was not resolved in PagerDuty within 10s")
        else:
            self.open_alert_key = None
            self.log("Incident resolved in PagerDuty")

    def teardown(self) -> None:
        if self.open_alert_key is not None:
            self.pagerduty.resolve(self.open_alert_key)
            self.log(f"Cleanup: resolved PagerDuty event {self.open_alert_key}")
        # The Core refuses to delete a secret that a task uses.
        if self.task_key is not None:
            self.client.tasks.delete(self.task_key)
        if self.secret_key is not None:
            self.client.secrets.delete(self.secret_key)
        super().teardown()
