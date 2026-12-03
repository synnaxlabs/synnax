#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Calls the Linear API as the Synnax Linear app.

The app is an OAuth app with client credentials on. Needs LINEAR_CLIENT_ID and
LINEAR_CLIENT_SECRET. Linear shows its changes as the app.
"""

import json
import os
import urllib.parse
import urllib.request
from collections.abc import Callable, Iterator, Sequence
from contextlib import AbstractContextManager, contextmanager
from typing import Any

LINEAR_OAUTH = "https://api.linear.app/oauth"
LINEAR_URL = "https://api.linear.app/graphql"
# Linear revokes every app token when a request asks for other scopes.
LINEAR_SCOPE = "read,write"
TEAM = "SY"
# The agent dispatcher starts the issues that carry this label.
LABEL = "agent-ready"

# Sends a JSON payload to a URL with headers and returns the response body.
Send = Callable[[str, dict[str, Any], dict[str, str]], bytes]
# Opens a Linear token for the length of a with block.
OpenToken = Callable[[], AbstractContextManager[str]]


@contextmanager
def linear_token() -> Iterator[str]:
    """Yields a short-lived Linear app token and revokes it on exit, so runs do not
    pile up toward Linear's limit of active tokens per app."""
    form = {
        "grant_type": "client_credentials",
        "client_id": os.environ["LINEAR_CLIENT_ID"],
        "client_secret": os.environ["LINEAR_CLIENT_SECRET"],
        "scope": LINEAR_SCOPE,
    }
    with urllib.request.urlopen(
        f"{LINEAR_OAUTH}/token", urllib.parse.urlencode(form).encode(), timeout=30
    ) as resp:
        token: str = json.load(resp)["access_token"]
    if os.environ.get("GITHUB_ACTIONS") == "true":
        print(f"::add-mask::{token}", flush=True)
    try:
        yield token
    finally:
        revoke = {"token": token, "token_type_hint": "access_token"}
        urllib.request.urlopen(
            f"{LINEAR_OAUTH}/revoke",
            urllib.parse.urlencode(revoke).encode(),
            timeout=30,
        ).close()


def post(url: str, payload: dict[str, Any], headers: dict[str, str]) -> bytes:
    """Posts payload as JSON and returns the response body."""
    request = urllib.request.Request(
        url,
        data=json.dumps(payload).encode(),
        headers={"Content-Type": "application/json", **headers},
    )
    with urllib.request.urlopen(request, timeout=30) as response:
        body: bytes = response.read()
    return body


def linear(
    send: Send, token: str, query: str, variables: dict[str, Any]
) -> dict[str, Any]:
    """Runs a GraphQL query or mutation and returns its data. Raises RuntimeError with
    the error codes only, since an error message can quote private input."""
    payload = {"query": query, "variables": variables}
    headers = {"Authorization": f"Bearer {token}"}
    body = json.loads(send(LINEAR_URL, payload, headers))
    if errors := body.get("errors"):
        codes = sorted({str(e.get("extensions", {}).get("code")) for e in errors})
        raise RuntimeError(f"the Linear API returned errors: {', '.join(codes)}")
    data: dict[str, Any] = body["data"]
    return data


def file_issue(
    send: Send,
    token: str,
    title: str,
    description: str,
    labels: Sequence[str] = (),
    issue_id: str | None = None,
) -> dict[str, str]:
    """Files an issue in the SY team with the label IDs, and returns its id and url.
    An issue_id, a UUID v4, lets a caller find the issue when the create times out."""
    teams = linear(
        send,
        token,
        "query($key: String!) { teams(filter: {key: {eq: $key}}) { nodes { id } } }",
        {"key": TEAM},
    )["teams"]["nodes"]
    issue = {
        "teamId": teams[0]["id"],
        "title": title,
        "description": description,
        "labelIds": list(labels),
    }
    if issue_id is not None:
        issue["id"] = issue_id
    created = linear(
        send,
        token,
        "mutation($input: IssueCreateInput!) "
        "{ issueCreate(input: $input) { issue { id url } } }",
        {"input": issue},
    )
    filed: dict[str, str] = created["issueCreate"]["issue"]
    return filed
