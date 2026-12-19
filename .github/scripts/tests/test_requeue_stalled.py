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
from datetime import UTC, datetime
from typing import Any

import pytest

import requeue_stalled
from requeue_stalled import (
    Lost,
    Unmarked,
    requeue,
    rerun_gates,
    stalled,
    sweep,
    ungated,
)

REPO = "synnaxlabs/synnax"
# The merge group of #9065 on 2026-12-02: seven apps added suites at 17:06 and GitHub
# started no workflow.
NOW = datetime(2026, 12, 2, 17, 27, tzinfo=UTC)


def entry(
    position: int,
    number: int,
    *,
    state: str = "AWAITING_CHECKS",
    created: str = "2026-12-02T17:06:11Z",
    suites: int = 7,
    actions: int = 0,
    base: str = "main",
    gate: str | None = None,
    alert: str | None = None,
) -> dict[str, Any]:
    return {
        "position": position,
        "state": state,
        "pullRequest": {
            "id": f"PR_{number}",
            "number": number,
            "headRefOid": f"{number:040d}",
            "baseRefName": base,
        },
        "headCommit": {
            "oid": f"{position:040x}",
            "checkSuites": {"nodes": [{"createdAt": created}] * suites},
            "actions": {"totalCount": actions},
            "status": {"context": {"state": gate} if gate else None},
            "alert": {"context": {"state": alert} if alert else None},
        },
    }


STALLED = entry(1, 9065)
STARTED = entry(1, 9066, actions=3, gate="PENDING")


class Api:
    """Records gh api calls and answers them in order. An answer that is an exception
    is raised."""

    def __init__(self, *answers: str | Exception) -> None:
        self.answers = list(answers)
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str) -> str:
        self.calls.append(args)
        answer = self.answers.pop(0)
        if isinstance(answer, Exception):
            raise answer
        return answer


def queue(*entries: dict[str, Any]) -> str:
    nodes = {"nodes": list(entries)}
    return json.dumps({"data": {"repository": {"mergeQueue": {"entries": nodes}}}})


def failed() -> subprocess.CalledProcessError:
    return subprocess.CalledProcessError(1, ["gh", "api"])


def queued(entry: bool) -> str:
    pull = {"mergeQueueEntry": {"position": 1} if entry else None}
    return json.dumps({"data": {"repository": {"pullRequest": pull}}})


def no_sleep(_: float) -> None:
    pass


def test_stalled_finds_a_group_without_actions() -> None:
    assert stalled([STALLED], NOW) is STALLED


def test_stalled_skips_a_group_with_actions() -> None:
    assert stalled([STARTED], NOW) is None


def test_stalled_waits_until_the_group_is_old_enough() -> None:
    # The slowest Actions suite of two weeks of merge groups came after 12 minutes.
    young = entry(1, 9065, created="2026-12-02T17:14:00Z")
    assert stalled([young], NOW) is None


def test_stalled_dates_the_group_by_its_oldest_suite() -> None:
    e = entry(1, 9065)
    e["headCommit"]["checkSuites"]["nodes"].append(
        {"createdAt": "2026-12-02T17:26:00Z"}
    )
    assert stalled([e], NOW) is e


def test_stalled_skips_a_group_with_no_suites() -> None:
    assert stalled([entry(1, 9065, suites=0)], NOW) is None


def test_stalled_skips_entries_not_awaiting_checks() -> None:
    assert stalled([entry(1, 9065, state="UNMERGEABLE")], NOW) is None
    unbuilt = entry(1, 9065, state="QUEUED")
    unbuilt["headCommit"] = None
    assert stalled([unbuilt], NOW) is None


def test_stalled_skips_a_stacked_pull_request() -> None:
    child = entry(1, 9065, base="parent")
    later = entry(2, 8476)
    assert stalled([child, later], NOW) is later


def test_stalled_returns_the_lowest_position() -> None:
    later = entry(2, 8476)
    assert stalled([entry(3, 9000), later, STARTED], NOW) is later


def test_requeue_jumps_the_first_entry() -> None:
    api = Api("{}", "{}")
    line = requeue(Api(), api, REPO, STALLED)
    assert "dequeuePullRequest" in api.calls[0][2]
    assert "id=PR_9065" in api.calls[0]
    assert "jump=true" in api.calls[1]
    assert line.startswith("Requeued #9065 at the front")


def test_requeue_does_not_jump_a_later_entry() -> None:
    api = Api("{}", "{}")
    line = requeue(Api(), api, REPO, entry(2, 8476))
    assert "jump=false" in api.calls[1]
    assert line == (
        "Requeued #8476 at the back: no CI run started in 20 minutes. "
        f"https://github.com/{REPO}/pull/8476"
    )


def test_requeue_retries_a_failed_add() -> None:
    read = Api(queued(False))
    write = Api("{}", failed(), "{}")
    line = requeue(read, write, REPO, STALLED, no_sleep)
    assert write.calls[1] == write.calls[2]
    assert line.startswith("Requeued #9065 at the front")


def test_requeue_accepts_a_failed_add_that_landed() -> None:
    write = Api("{}", failed())
    line = requeue(Api(queued(True)), write, REPO, STALLED, no_sleep)
    assert len(write.calls) == 2
    assert line.startswith("Requeued #9065 at the front")


def test_requeue_falls_back_to_the_async_merge_api() -> None:
    read = Api(queued(False), queued(False), queued(False))
    write = Api("{}", failed(), failed(), failed(), "{}")
    line = requeue(read, write, REPO, STALLED, no_sleep)
    assert write.calls[4] == (
        f"repos/{REPO}/pulls/9065/merge-async",
        *("-X", "PUT", "-f", "merge_action=merge_queue"),
        *("-f", f"sha={9065:040d}"),
    )
    assert "asynchronous merge API" in line


def test_requeue_raises_lost_when_every_add_fails() -> None:
    read = Api(*[queued(False)] * 3, failed())
    write = Api("{}", *[failed()] * 4)
    with pytest.raises(Lost) as e:
        requeue(read, write, REPO, STALLED, no_sleep)
    assert e.value.args == (9065,)


def test_requeue_stops_when_the_dequeue_fails() -> None:
    write = Api(failed())
    with pytest.raises(subprocess.CalledProcessError):
        requeue(Api(queued(True)), write, REPO, STALLED, no_sleep)
    assert len(write.calls) == 1


def test_requeue_raises_lost_when_a_failed_dequeue_cannot_be_checked() -> None:
    with pytest.raises(Lost):
        requeue(Api(failed()), Api(failed()), REPO, STALLED, no_sleep)


def test_requeue_adds_after_a_failed_dequeue_that_landed() -> None:
    write = Api(failed(), "{}")
    line = requeue(Api(queued(False)), write, REPO, STALLED, no_sleep)
    assert "enqueuePullRequest" in write.calls[1][2]
    assert line.startswith("Requeued #9065")


# Relay run 50419271026 of #12576: its checkout timed out, so the Review gate never
# ran.
def run(
    *,
    id: int = 50419271026,
    status: str = "completed",
    conclusion: str | None = "failure",
    attempt: int = 1,
    updated: str = "2026-12-02T17:20:00Z",
) -> str:
    return json.dumps(
        {
            "id": id,
            "status": status,
            "conclusion": conclusion,
            "run_attempt": attempt,
            "created_at": "2026-12-02T17:10:00Z",
            "updated_at": updated,
            "html_url": f"https://github.com/{REPO}/actions/runs/{id}",
        }
    )


GATE_ID = 50419300000


PASSED = run(conclusion="success")
GATED = entry(1, 9066, actions=3, gate="SUCCESS")
UNGATED = entry(2, 12576, actions=3)
LATER = entry(3, 9000, actions=3)


def rerun_of(id: int, how: str = "rerun-failed-jobs") -> tuple[str, ...]:
    return (f"repos/{REPO}/actions/runs/{id}/{how}", "-X", "POST")


def test_ungated_finds_groups_with_no_review_gate() -> None:
    assert ungated([UNGATED, GATED, entry(3, 9000, state="UNMERGEABLE")]) == [UNGATED]


def test_ungated_counts_a_pending_review_gate() -> None:
    assert ungated([entry(1, 9066, gate="PENDING")]) == []


def test_rerun_gates_reruns_a_failed_relay() -> None:
    read = Api(run())
    rerun = Api("")
    lines = rerun_gates(read, rerun, REPO, [GATED, UNGATED], NOW)
    assert lines == [
        (
            "Reran the relay of #12576. "
            f"https://github.com/{REPO}/actions/runs/50419271026",
            False,
        )
    ]
    assert read.calls[0][0] == (
        f"repos/{REPO}/actions/workflows/relay.merge-group.yaml/runs"
        f"?head_sha={2:040x}&event=merge_group&per_page=1"
    )
    assert rerun.calls == [rerun_of(50419271026)]


def test_rerun_gates_reruns_a_timed_out_relay() -> None:
    rerun = Api("")
    assert rerun_gates(Api(run(conclusion="timed_out")), rerun, REPO, [UNGATED], NOW)
    assert rerun.calls == [rerun_of(50419271026)]


def test_rerun_gates_reruns_the_failed_gate_run_of_a_relay_that_passed() -> None:
    read = Api(PASSED, run(id=GATE_ID))
    rerun = Api("")
    lines = rerun_gates(read, rerun, REPO, [UNGATED], NOW)
    assert lines[0][0].startswith("Reran the Review gate run of #12576")
    assert read.calls[1] == (
        f"repos/{REPO}/actions/workflows/check.review.queue.yaml/runs"
        "?event=workflow_dispatch&created=%3E%3D2026-12-02T17:10:00Z&per_page=100",
        "--jq",
        f'[.workflow_runs[] | select(.display_title == "Review gate {2:040x}")][0]',
    )
    assert rerun.calls == [rerun_of(GATE_ID)]


def test_rerun_gates_reruns_a_passed_relay_whose_gate_run_is_missing() -> None:
    rerun = Api("")
    lines = rerun_gates(Api(PASSED, "null"), rerun, REPO, [UNGATED], NOW)
    assert lines[0][0].startswith("Reran the relay of #12576")
    assert rerun.calls == [rerun_of(50419271026, "rerun")]


def test_rerun_gates_waits_for_a_late_gate_run() -> None:
    recent = run(conclusion="success", updated="2026-12-02T17:24:00Z")
    rerun = Api()
    assert rerun_gates(Api(recent, "null"), rerun, REPO, [UNGATED], NOW) == []
    assert rerun.calls == []


def test_rerun_gates_skips_a_gate_run_that_runs_or_passed() -> None:
    running = run(id=GATE_ID, status="in_progress", conclusion=None)
    passed = run(id=GATE_ID, conclusion="success")
    read = Api(PASSED, running, PASSED, passed)
    rerun = Api()
    assert rerun_gates(read, rerun, REPO, [UNGATED, LATER], NOW) == []
    assert rerun.calls == []


def test_rerun_gates_skips_a_relay_that_runs_or_has_no_run() -> None:
    read = Api(run(status="in_progress", conclusion=None), "null")
    rerun = Api()
    assert rerun_gates(read, rerun, REPO, [UNGATED, LATER], NOW) == []
    assert rerun.calls == []


def alert_of(sha: str, what: str) -> tuple[str, ...]:
    return (
        f"repos/{REPO}/statuses/{sha}",
        *("-f", "state=failure", "-f", "context=Relay alert"),
        *("-f", f"description=The {what} ran 3 times"),
        *("-f", f"target_url=https://github.com/{REPO}/actions/runs/50419271026"),
    )


def test_rerun_gates_alerts_and_marks_the_commit_on_the_first_sweep() -> None:
    rerun = Api("")
    lines = rerun_gates(Api(run(attempt=3)), rerun, REPO, [UNGATED], NOW)
    assert len(lines) == 1
    assert lines[0][0].startswith("The relay of #12576 ran 3 times")
    assert lines[0][1] is True
    assert rerun.calls == [alert_of(f"{2:040x}", "relay")]


def test_rerun_gates_stays_quiet_on_a_marked_commit() -> None:
    marked = entry(2, 12576, actions=3, alert="FAILURE")
    rerun = Api()
    assert rerun_gates(Api(run(attempt=3)), rerun, REPO, [marked], NOW) == []
    assert rerun.calls == []


def test_rerun_gates_alerts_once_a_missing_gate_run_outlasts_the_wait() -> None:
    # A third relay attempt passed 7 minutes ago, and no gate run started.
    passed = run(conclusion="success", attempt=3)
    rerun = Api("")
    lines = rerun_gates(Api(passed, "null"), rerun, REPO, [UNGATED], NOW)
    assert lines[0][0].startswith("The relay of #12576 ran 3 times")
    assert rerun.calls == [alert_of(f"{2:040x}", "relay")]


def test_rerun_gates_alerts_for_a_failed_last_gate_run() -> None:
    rerun = Api("")
    read = Api(PASSED, run(id=GATE_ID, attempt=3))
    lines = rerun_gates(read, rerun, REPO, [UNGATED], NOW)
    assert lines[0][0].startswith("The Review gate run of #12576 ran 3 times")
    assert rerun.calls[0][6] == "description=The Review gate run ran 3 times"


def test_rerun_gates_raises_unmarked_with_the_lines_when_the_mark_fails() -> None:
    read = Api(run(attempt=3), run(id=7))
    with pytest.raises(Unmarked) as e:
        rerun_gates(read, Api(failed(), ""), REPO, [UNGATED, LATER], NOW)
    assert [act for _, act in e.value.lines] == [True, False]
    assert e.value.numbers == [12576]


def test_rerun_gates_keeps_going_after_a_last_attempt() -> None:
    read = Api(run(attempt=3), run(id=7))
    lines = rerun_gates(read, Api("", ""), REPO, [UNGATED, LATER], NOW)
    assert [act for _, act in lines] == [True, False]
    assert lines[1][0].startswith("Reran the relay of #9000")


def test_sweep_reads_once_and_writes_nothing_when_no_group_stalled() -> None:
    read = Api(queue(STARTED))
    write = Api()
    assert sweep(read, write, Api(), REPO, NOW) == []
    assert len(read.calls) == 1
    assert write.calls == []


def test_sweep_requeues_the_stalled_group() -> None:
    read = Api(queue(STARTED, entry(2, 8476)), "null")
    write = Api("{}", "{}")
    lines = sweep(read, write, Api(), REPO, NOW, no_sleep)
    assert len(lines) == 1
    assert lines[0][0].startswith("Requeued #8476")
    assert lines[0][1] is True
    assert "owner=synnaxlabs" in read.calls[0]


def test_sweep_requeues_and_reruns_in_one_pass() -> None:
    read = Api(queue(GATED, entry(2, 8476), entry(3, 12576, actions=3)), "null", run())
    write = Api("{}", "{}")
    rerun = Api("")
    lines = sweep(read, write, rerun, REPO, NOW, no_sleep)
    assert [line[:12] for line, _ in lines] == ["Requeued #84", "Reran the re"]
    assert len(rerun.calls) == 1


def test_main_prints_a_rerun_only_to_stderr(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
    monkeypatch.setenv("RERUN_TOKEN", "token")
    monkeypatch.setattr(requeue_stalled, "sweep", lambda *_: [("Reran", False)])
    requeue_stalled.main()
    out = capsys.readouterr()
    assert out.out == ""
    assert out.err == "Reran\n"


def test_main_prints_a_link_to_a_lost_pull_request(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    def lost(*_: Any) -> None:
        raise Lost(9065)

    monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
    monkeypatch.setenv("RERUN_TOKEN", "token")
    monkeypatch.setattr(requeue_stalled, "sweep", lost)
    with pytest.raises(SystemExit):
        requeue_stalled.main()
    assert capsys.readouterr().out == (
        "Could not requeue #9065: it may be out of the merge queue. Check it and add "
        f"it again by hand. https://github.com/{REPO}/pull/9065\n"
    )


def test_rerun_gates_skips_a_cancelled_relay() -> None:
    rerun = Api()
    cancelled = run(conclusion="cancelled")
    assert rerun_gates(Api(cancelled), rerun, REPO, [UNGATED], NOW) == []
    assert rerun.calls == []


def test_main_reruns_with_the_rerun_token(monkeypatch: pytest.MonkeyPatch) -> None:
    sent: list[tuple[list[str], str | None]] = []

    def fake_run(cmd: list[str], **kwargs: Any) -> subprocess.CompletedProcess[str]:
        env = kwargs["env"]
        sent.append((cmd, None if env is None else env["GH_TOKEN"]))
        return subprocess.CompletedProcess(cmd, 0, stdout="")

    def calls_each(read: Any, write: Any, rerun: Any, *_: Any) -> list[Any]:
        read("r")
        write("w")
        rerun("x")
        return []

    monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
    monkeypatch.setenv("RERUN_TOKEN", "rerun-token")
    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr(requeue_stalled, "sweep", calls_each)
    requeue_stalled.main()
    assert sent[0][0][0].endswith("gh_api.sh")
    assert [(cmd[-1], token) for cmd, token in sent] == [
        ("r", None),
        ("w", None),
        ("x", "rerun-token"),
    ]


def test_sweep_keeps_the_requeue_line_when_a_mark_fails() -> None:
    read = Api(queue(GATED, entry(2, 8476), entry(3, 12576, actions=3)), "null")
    read.answers.append(run(attempt=3))
    with pytest.raises(Unmarked) as e:
        sweep(read, Api("{}", "{}"), Api(failed()), REPO, NOW, no_sleep)
    assert [line[:12] for line, _ in e.value.lines] == ["Requeued #84", "The relay of"]


def test_main_prints_the_lines_and_fails_when_a_mark_fails(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    def unmarked(*_: Any) -> None:
        raise Unmarked([("Alert", True)], [12576])

    monkeypatch.setenv("GITHUB_REPOSITORY", REPO)
    monkeypatch.setenv("RERUN_TOKEN", "token")
    monkeypatch.setattr(requeue_stalled, "sweep", unmarked)
    with pytest.raises(SystemExit):
        requeue_stalled.main()
    out = capsys.readouterr()
    assert out.out == "Alert\n"
    assert out.err == "Could not post the Relay alert status of #12576.\n"
