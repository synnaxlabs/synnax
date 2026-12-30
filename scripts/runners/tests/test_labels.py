#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
import synnax as sy

from conftest import Client, Clock, Server, disabled_log, github
from github import API, REPO
from labels import BATCH, RETRY, Labels

IID = "i-0aaa"
RUNNER = f"ubuntu-build-bot-{IID}"
NOW = sy.TimeStamp(1_800_000_000 * sy.TimeSpan.SECOND)
OWN = {"self-hosted", "Linux", "X64", "ubuntu-build-bot"}
OLD = {"self-hosted", "Linux", "X64", "old"}


def instance(name: str) -> dict:
    return {"state": "running", "tags": {"RunnerOS": "ubuntu", "Name": name}}


FOUND = {IID: instance("ubuntu-build-new")}


@pytest.fixture
def server() -> Server:
    server = Server(Clock())
    server.registered[RUNNER] = 7
    return server


@pytest.fixture
def labels(client: Client, server: Server) -> Labels:
    return Labels(github=github(server), log=disabled_log(client))


def changed(server: Server) -> list[str]:
    """The path of each label change that GitHub got."""
    return [
        r.full_url.split("/actions/")[1]
        for r in server.requests
        if r.get_method() == "PUT"
    ]


class TestLabels:
    """Tests for keeping the labels of the listed runners those of their pools."""

    def test_should_set_labels_that_differ_from_the_pool(
        self, client: Client, server: Server, labels: Labels
    ) -> None:
        labels.step({RUNNER: OLD}, found=FOUND, now=NOW)
        assert changed(server) == ["runners/7/labels"]
        assert server.requests[-1].data == b'{"labels": ["ubuntu-build-bot"]}'
        assert client.written("log") == [[f"{RUNNER} labels set to ubuntu-build-bot"]]

    @pytest.mark.parametrize(
        ("runner", "found"),
        [
            (RUNNER, {IID: instance("synnax-host-1")}),
            (RUNNER, {IID: {"state": "running", "tags": {}}}),
            (RUNNER, {}),
            ("macos-build-bot", FOUND),
        ],
    )
    def test_should_leave_a_runner_outside_every_pool(
        self, server: Server, labels: Labels, runner: str, found: dict[str, dict]
    ) -> None:
        labels.step({runner: OLD}, found=found, now=NOW)
        assert server.requests == []

    def test_should_call_nothing_when_the_labels_match(
        self, server: Server, labels: Labels
    ) -> None:
        labels.step({RUNNER: OWN}, found=FOUND, now=NOW)
        assert server.requests == []

    def test_should_wait_before_it_changes_a_runner_again(
        self, server: Server, labels: Labels
    ) -> None:
        for now in (NOW, NOW + RETRY - sy.TimeSpan.SECOND):
            labels.step({RUNNER: OLD}, found=FOUND, now=now)
        assert len(changed(server)) == 1
        labels.step({RUNNER: OLD}, found=FOUND, now=NOW + RETRY)
        assert len(changed(server)) == 2

    def test_should_change_a_limited_number_of_runners_in_a_step(
        self, server: Server, labels: Labels
    ) -> None:
        found = {f"i-{i:04}": instance("ubuntu-build-new") for i in range(BATCH + 1)}
        server.registered = {f"ubuntu-build-bot-{iid}": 1 for iid in found}
        listed = dict.fromkeys(server.registered, OLD)
        labels.step(listed, found=found, now=NOW)
        assert len(changed(server)) == BATCH
        labels.step(listed, found=found, now=NOW)
        assert len(changed(server)) == BATCH + 1

    def test_should_log_a_failure_and_go_on_with_the_others_in_the_next_step(
        self, client: Client, server: Server, labels: Labels
    ) -> None:
        other = "ubuntu-build-bot-i-0bbb"
        server.registered[other] = 8
        listed = {RUNNER: OLD, other: OLD}
        found = FOUND | {"i-0bbb": instance("ubuntu-build-new")}
        server.failures[f"{API}/repos/{REPO}/actions/runners/7/labels"] = 403
        labels.step(listed, found=found, now=NOW)
        assert changed(server) == ["runners/7/labels"]
        (lines,) = client.written("log")
        assert f"[ERROR] {RUNNER} labels failed: HTTPError" in str(lines)
        labels.step(listed, found=found, now=NOW)
        assert changed(server) == ["runners/7/labels", "runners/8/labels"]
