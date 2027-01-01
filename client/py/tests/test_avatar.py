#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import base64
from uuid import uuid4 as uuid

import pytest

import synnax as sy
from tests.user import create_user, log_in

# A PNG file of one pixel.
PICTURE = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAA"
    "AABJRU5ErkJggg=="
)


@pytest.mark.user
class TestAvatar:
    @pytest.fixture
    def user(self, client: sy.Synnax, empty_role: sy.Role) -> sy.user.User:
        return create_user(client, str(uuid()), "synnax-password", empty_role.key)

    def test_set(self, client: sy.Synnax, user: sy.user.User) -> None:
        """Should give a user a picture that the Core stores as a JPEG."""
        client.avatars.set(PICTURE, user.key)
        [avatar] = client.avatars.retrieve([user.key])
        assert avatar.subject == sy.user.resource_id(user.key)
        assert avatar.source == "uploaded"
        assert avatar.image.startswith(b"\xff\xd8\xff")

    def test_remove(self, client: sy.Synnax, user: sy.user.User) -> None:
        """Should record that a user wants no picture."""
        client.avatars.set(PICTURE, user.key)
        client.avatars.remove(user.key)
        [avatar] = client.avatars.retrieve([user.key])
        assert avatar.source == "removed"

    def test_reset(self, client: sy.Synnax, user: sy.user.User) -> None:
        """Should delete the avatar of a user."""
        client.avatars.remove(user.key)
        client.avatars.reset(user.key)
        assert client.avatars.retrieve([user.key]) == []

    def test_caller(self, client: sy.Synnax, empty_role: sy.Role) -> None:
        """Should change and read the caller's own avatar by default."""
        username = str(uuid())
        user = create_user(client, username, "synnax-password", empty_role.key)
        caller = log_in(username, "synnax-password")
        assert caller.avatars.retrieve() == []
        caller.avatars.set(PICTURE)
        [avatar] = caller.avatars.retrieve()
        assert avatar.subject == sy.user.resource_id(user.key)
        caller.avatars.remove()
        [avatar] = caller.avatars.retrieve()
        assert avatar.source == "removed"
        caller.avatars.reset()
        assert caller.avatars.retrieve() == []

    def test_no_avatar(self, client: sy.Synnax, user: sy.user.User) -> None:
        """Should leave out a user with no avatar."""
        assert client.avatars.retrieve([user.key]) == []

    def test_no_users(self, client: sy.Synnax, empty_role: sy.Role) -> None:
        """Should return no avatars, not the caller's, for an empty list."""
        username = str(uuid())
        create_user(client, username, "synnax-password", empty_role.key)
        caller = log_in(username, "synnax-password")
        caller.avatars.set(PICTURE)
        assert caller.avatars.retrieve([]) == []

    def test_invalid_image(self, client: sy.Synnax, user: sy.user.User) -> None:
        """Should refuse a file that is not a picture."""
        with pytest.raises(sy.ValidationError, match="image"):
            client.avatars.set(b"not an image", user.key)

    def test_access_denied(
        self, client: sy.Synnax, user: sy.user.User, empty_role: sy.Role
    ) -> None:
        """Should deny a caller that may not change another user's avatar."""
        username = str(uuid())
        create_user(client, username, "synnax-password", empty_role.key)
        caller = log_in(username, "synnax-password")
        with pytest.raises(sy.AccessDenied):
            caller.avatars.set(PICTURE, user.key)
        with pytest.raises(sy.AccessDenied):
            caller.avatars.remove(user.key)
        client.avatars.remove(user.key)
        with pytest.raises(sy.AccessDenied):
            caller.avatars.reset(user.key)
        with pytest.raises(sy.AccessDenied):
            caller.avatars.retrieve([user.key])
