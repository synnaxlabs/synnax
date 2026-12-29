#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterator
from typing import override
from uuid import uuid4

import pytest
from pydantic import BaseModel

import synnax as sy
from freighter.mock import MockUnaryClient
from synnax import git, secret
from synnax.git import remote
from x.testutil import assert_eventually

# Nothing listens on this port, so each fetch ends at once with an error.
URL = "https://127.0.0.1:9/fridge/rig.git"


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


class _PushClient(MockUnaryClient):
    """Answers a push with push, because the test Core has no Git host."""

    def __init__(self, push: remote.Push) -> None:
        super().__init__()
        self.push = push

    @override
    def send[RQ: BaseModel, RS: BaseModel](
        self,
        target: str,
        req: RQ,
        res_t: type[RS],
        *,
        params: dict[str, str] | None = None,
    ) -> RS:
        assert target == "/git/push"
        return res_t.model_validate({"push": self.push.model_dump(mode="json")})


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
            remote.PushedPush(commit="3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e"),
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
        assert git.Client(client=_PushClient(push)).push() == push

    def test_push_unreachable(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should fail to push when the host does not answer."""
        with pytest.raises(Exception, match=r"127\.0\.0\.1:9"):
            client.git.push()

    def test_push_no_remote(self, client: sy.Synnax, created: remote.Remote) -> None:
        """Should fail to push when the Core has no remote."""
        client.git.remotes.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.git.push()
