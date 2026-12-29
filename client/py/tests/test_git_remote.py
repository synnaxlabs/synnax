#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from collections.abc import Iterator
from typing import Any, override
from uuid import UUID, uuid4

import pydantic
import pytest
from pydantic import BaseModel

import synnax as sy
from alamos import NOOP
from freighter import UnaryClient
from freighter.mock import MockUnaryClient
from synnax import git, impact, resource, secret
from synnax.exceptions import create_registry
from synnax.git import remote, unit
from synnax.transport import Transport
from tests.http_core import HTTPCore
from x.testutil import assert_eventually

# Nothing listens on this port, so each fetch ends at once with an error.
URL = "https://127.0.0.1:9/fridge/rig.git"

PROJECT = UUID("3f9f1f6e-3b57-4c0e-9d5a-6c1c1d0c7f11")
COLOR = resource.ID(type="color", key=str(PROJECT))
COMMIT = "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e"
NOT_FULL_HASHES = [COMMIT[:10], COMMIT.upper(), f"{COMMIT} ", ""]
EVENTS = "projects/rig/logs/events.json"
PLAN: dict[str, Any] = {
    "project": str(PROJECT),
    "lines": [],
    "holders": {"entries": [], "kept": 0, "token": "", "records": []},
    "token": "5e",
    "path": "projects/rig",
    "commit": COMMIT,
    "candidates": [],
}
RESTORE_PLAN: dict[str, Any] = {
    "project": str(PROJECT),
    "lines": [],
    "holders": {"entries": [], "kept": 0, "token": "", "records": []},
    "token": "5e",
    "folder": "config/projects/rig",
    "commit": COMMIT,
    "lost_edits": 2,
}
NO_PULL: dict[str, Any] = {
    "path": "",
    "new_project": False,
    "no_base": False,
    "picks": [],
    "holder_picks": {},
}


GLOBAL_RESTORE: dict[str, Any] = {
    "commit": COMMIT,
    "new_project": False,
    "picks": [],
    "holder_picks": {},
}


@pytest.fixture
def token(client: sy.Synnax) -> secret.Secret:
    return client.secrets.create(name=f"Git token {uuid4()}", value="abc")


@pytest.fixture
def created(client: sy.Synnax, token: secret.Secret) -> Iterator[remote.Remote]:
    # A Core holds one remote, and other tests may leave theirs.
    client.git.remotes.delete([r.key for r in client.git.remotes.retrieve()])
    r = client.git.remotes.create(
        remote.Remote(url=URL, auth=remote.TokenAuth(username="rig", token=token.key))
    )
    yield r
    client.git.remotes.delete(r.key)


class _GitClient(MockUnaryClient):
    """Answers each request with res, because the test Core has no Git host."""

    def __init__(self, res: dict[str, Any]) -> None:
        super().__init__()
        self.res = res
        self.sent: list[tuple[str, dict[str, Any]]] = []

    @override
    def send[RQ: BaseModel, RS: BaseModel](
        self,
        target: str,
        req: RQ,
        res_t: type[RS],
        *,
        params: dict[str, str] | None = None,
    ) -> RS:
        self.sent.append((target, req.model_dump(mode="json", exclude_none=True)))
        return res_t.model_validate(self.res)


def git_client(client: UnaryClient) -> git.Client:
    return git.Client(client=client, no_read_timeout=client)


@pytest.mark.git
def test_slow_host() -> None:
    """Should wait longer than the read timeout for a request that can wait for the Git
    host, and send each one once.
    """
    core = HTTPCore()
    try:
        transport = Transport(
            url=core.url,
            instrumentation=NOOP,
            registry=create_registry(),
            read_timeout=0.1,
            replayable=lambda _target, _params: True,
        )
        client = git.Client(
            client=transport.unary, no_read_timeout=transport.no_read_timeout
        )
        core.delay = 0.3
        core.replies = [
            (200, '{"units": []}'),
            (200, f'{{"commit": "{COMMIT}"}}'),
            (200, '{"push": {"type": "up_to_date"}}'),
            (200, json.dumps(PLAN)),
            (200, json.dumps(PLAN)),
            (200, json.dumps(RESTORE_PLAN)),
            (200, json.dumps(RESTORE_PLAN)),
        ]
        assert client.changes.retrieve() == []
        assert client.commit("Change the colors") == COMMIT
        assert client.push() == remote.UpToDatePush()
        client.pull(client.plan_pull())
        client.restore(client.plan_restore(COMMIT))
        assert [path.removeprefix("/api/v1") for path, _ in core.sent] == [
            "/git/change/retrieve",
            "/git/commit",
            "/git/push",
            "/impact/pull/plan",
            "/impact/pull/apply",
            "/impact/restore/plan",
            "/impact/restore/apply",
        ]
    finally:
        core.close()


@pytest.mark.git
class TestGitRemote:
    def test_create(self, token: secret.Secret, created: remote.Remote) -> None:
        """Should follow the main branch and trust the system roots by default."""
        assert created.url == URL
        assert created.branch == "main"
        assert created.folder == ""
        assert isinstance(created.auth, remote.TokenAuth)
        assert created.auth.token == token.key
        assert created.auth.server_trust.type == "system_roots"

    def test_create_second(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should refuse a second remote."""
        with pytest.raises(sy.ValidationError, match="has a Git remote already"):
            client.git.remotes.create(
                remote.Remote(
                    url="https://github.com/fridge/rig.git", auth=created.auth
                )
            )

    def test_refuse_password_in_url(self, created: remote.Remote) -> None:
        """Should refuse a password in the address, before any send."""
        with pytest.raises(ValueError, match="url"):
            remote.Remote(
                url="https://rig:abc@github.com/fridge/rig.git", auth=created.auth
            )

    def test_retrieve(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should retrieve the remote by its key, by a filter, and as the only one."""
        assert client.git.remotes.retrieve(created.key) == created
        assert client.git.remotes.retrieve(one=True) == created
        assert client.git.remotes.retrieve() == [created]
        assert client.git.remotes.retrieve(key=[uuid4()]) == []
        with pytest.raises(sy.NotFoundError):
            client.git.remotes.retrieve(uuid4())

    def test_dispatch(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should change a field and refuse a change that is not valid."""
        client.git.remotes.dispatch(
            created.key,
            remote.set(remote.SetPayload(path=["folder"], value="synnax")),
        )
        assert client.git.remotes.retrieve(created.key).folder == "synnax"
        with pytest.raises(sy.ValidationError, match="branch"):
            client.git.remotes.dispatch(
                created.key,
                remote.set(remote.SetPayload(path=["branch"], value="stand..3")),
            )

    def test_status(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should tell in the status of the remote that a fetch failed."""

        def failed() -> None:
            [status] = client.statuses.retrieve(
                owners=[remote.resource_id(created.key)]
            )
            assert status.variant == "error"
            assert status.name == URL
            assert status.message == "Failed to fetch main"

        assert_eventually(failed)

    def test_delete(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should delete the remote."""
        client.git.remotes.delete(created.key)
        assert client.git.remotes.retrieve() == []

    @pytest.mark.parametrize(
        "push",
        [
            remote.UpToDatePush(),
            remote.PushedPush(commit=COMMIT),
            remote.ConflictPush(
                branch="synnax/3b4fcf4924", files=["channels/pumps.json"]
            ),
            remote.RefusedPush(
                branch="synnax/3b4fcf4924",
                pull_request_url="https://github.com/fridge/rig/pull/new/synnax",
                message="GH006: Protected branch.",
            ),
        ],
    )
    def test_push(self, push: remote.Push) -> None:
        """Should return what became of the push."""
        client = _GitClient({"push": push.model_dump(mode="json")})
        assert git_client(client).push() == push
        assert client.sent == [("/git/push", {})]

    def test_changes(self) -> None:
        """Should return the changed files of each unit."""
        units = [
            unit.Changes(
                files=[
                    unit.FileChange(
                        path="colors/colors.json", kind="added", records=[COLOR]
                    )
                ]
            ),
            unit.Changes(
                project=PROJECT,
                files=[
                    unit.FileChange(
                        path=EVENTS, kind="removed", records=[], conflict=True
                    )
                ],
            ),
        ]
        client = _GitClient({"units": [u.model_dump(mode="json") for u in units]})
        assert git_client(client).changes.retrieve() == units
        assert client.sent == [("/git/change/retrieve", {})]

    def test_commit_global(self) -> None:
        """Should commit the Global tier when no project is given."""
        client = _GitClient({"commit": COMMIT})
        assert git_client(client).commit("Change the colors") == COMMIT
        assert client.sent == [("/git/commit", {"message": "Change the colors"})]

    @pytest.mark.parametrize("paths", [[EVENTS], []])
    def test_commit_paths(self, paths: list[str]) -> None:
        """Should send the given files of a project, also when there are none."""
        client = _GitClient({"commit": COMMIT})
        git_client(client).commit("Change the rig", project=PROJECT, paths=paths)
        assert client.sent == [
            (
                "/git/commit",
                {
                    "message": "Change the rig",
                    "project": str(PROJECT),
                    "paths": paths,
                },
            )
        ]

    def test_changes_no_remote(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should fail to list and to commit when the Core has no remote."""
        client.git.remotes.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.git.changes.retrieve()
        with pytest.raises(sy.NotFoundError):
            client.git.commit("Change the colors")

    def test_push_unreachable(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should fail to push when the host does not answer."""
        with pytest.raises(Exception, match=r"127\.0\.0\.1:9"):
            client.git.push()

    def test_push_no_remote(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should fail to push when the Core has no remote."""
        client.git.remotes.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.git.push()

    def test_plan_pull_no_remote(
        self, client: sy.Synnax, created: remote.Remote
    ) -> None:
        """Should fail to plan a pull when the Core has no remote."""
        client.git.remotes.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.git.plan_pull()

    def test_plan_pull_global(self) -> None:
        """Should plan a pull of the Global tier when no unit is given."""
        client = _GitClient(PLAN)
        git_client(client).plan_pull()
        assert client.sent == [("/impact/pull/plan", NO_PULL)]

    def test_pull(self) -> None:
        """Should pull the commit of the plan with its request and its token."""
        client = _GitClient(PLAN)
        c = git_client(client)
        plan = c.plan_pull(
            project=PROJECT,
            picks=[impact.UnitPick(path="logs/events.json", choice="apply")],
            holder_picks=[impact.Pick(record=COLOR, effect="delete")],
        )
        assert plan.path == "projects/rig"
        assert plan.commit == COMMIT
        assert plan.base_commit is None
        assert c.pull(plan).project == PROJECT
        req = {
            **NO_PULL,
            "project": str(PROJECT),
            "picks": [{"path": "logs/events.json", "choice": "apply"}],
            "holder_picks": {str(COLOR): "delete"},
        }
        assert client.sent == [
            ("/impact/pull/plan", req),
            ("/impact/pull/apply", {**req, "commit": COMMIT, "token": "5e"}),
        ]

    def test_plan_pull_new_project(self) -> None:
        """Should name a folder at a commit, for a new project with no base."""
        client = _GitClient(PLAN)
        git_client(client).plan_pull(
            path="projects/rig", commit=COMMIT, new_project=True, no_base=True
        )
        [(_, req)] = client.sent
        assert req == {
            **NO_PULL,
            "path": "projects/rig",
            "commit": COMMIT,
            "new_project": True,
            "no_base": True,
        }

    def test_plan_pull_two_picks(self) -> None:
        """Should refuse two picks for one path before any request."""
        client = _GitClient(PLAN)
        with pytest.raises(sy.ValidationError, match="two picks for the path logs/"):
            git_client(client).plan_pull(
                picks=[impact.UnitPick(path="logs/events.json")] * 2
            )
        assert client.sent == []

    @pytest.mark.parametrize("commit", NOT_FULL_HASHES)
    def test_plan_pull_not_a_full_hash(self, commit: str) -> None:
        """Should refuse a commit that is not a full hash before any request."""
        client = _GitClient(PLAN)
        with pytest.raises(pydantic.ValidationError, match="commit"):
            git_client(client).plan_pull(commit=commit)
        assert client.sent == []

    def test_plan_restore_global(self) -> None:
        """Should plan a restore of the Global tier when no unit is given."""
        client = _GitClient(RESTORE_PLAN)
        git_client(client).plan_restore(COMMIT)
        assert client.sent == [("/impact/restore/plan", GLOBAL_RESTORE)]

    def test_restore(self) -> None:
        """Should restore with the request and the token of the plan."""
        client = _GitClient(RESTORE_PLAN)
        c = git_client(client)
        plan = c.plan_restore(
            COMMIT,
            project=PROJECT,
            picks=[impact.UnitPick(path="logs/events.json", choice="keep")],
            holder_picks=[impact.Pick(record=COLOR, effect="delete")],
        )
        assert plan.folder == "config/projects/rig"
        assert plan.commit == COMMIT
        assert plan.lost_edits == 2
        assert plan.restored is None
        client.res = {**RESTORE_PLAN, "restored": COMMIT}
        assert c.restore(plan).restored == COMMIT
        req = {
            **GLOBAL_RESTORE,
            "project": str(PROJECT),
            "picks": [{"path": "logs/events.json", "choice": "keep"}],
            "holder_picks": {str(COLOR): "delete"},
        }
        assert client.sent == [
            ("/impact/restore/plan", req),
            ("/impact/restore/apply", {**req, "token": "5e"}),
        ]

    @pytest.mark.parametrize("folder", ["config/projects/rig", ""])
    def test_plan_restore_folder(self, folder: str) -> None:
        """Should name a folder, also the root of the repository."""
        client = _GitClient(RESTORE_PLAN)
        git_client(client).plan_restore(COMMIT, folder=folder, new_project=True)
        [(_, req)] = client.sent
        assert req == {**GLOBAL_RESTORE, "folder": folder, "new_project": True}

    def test_plan_restore_two_picks(self) -> None:
        """Should refuse two picks for one path before any request."""
        client = _GitClient(RESTORE_PLAN)
        with pytest.raises(sy.ValidationError, match="two picks for the path logs/"):
            git_client(client).plan_restore(
                COMMIT, picks=[impact.UnitPick(path="logs/events.json")] * 2
            )
        assert client.sent == []

    @pytest.mark.parametrize("commit", NOT_FULL_HASHES)
    def test_plan_restore_not_a_full_hash(self, commit: str) -> None:
        """Should refuse a commit that is not a full hash before any request."""
        client = _GitClient(RESTORE_PLAN)
        with pytest.raises(pydantic.ValidationError, match="commit"):
            git_client(client).plan_restore(commit)
        assert client.sent == []
