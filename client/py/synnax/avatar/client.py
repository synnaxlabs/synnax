#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import resource
from synnax.avatar.types_gen import Avatar
from synnax.user.types_gen import Key as UserKey, resource_id
from x.codec import Bytes


class _SetRequest(BaseModel):
    subject: resource.ID | None = None
    image: Bytes


class _RemoveRequest(BaseModel):
    subject: resource.ID | None = None


class _ResetRequest(BaseModel):
    subject: resource.ID | None = None


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []


class _RetrieveResponse(BaseModel):
    avatars: list[Avatar] = []


def _subject(user: UserKey | None) -> resource.ID | None:
    return None if user is None else resource_id(user)


class Client:
    """Uploads, removes, resets, and reads the pictures of users."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    def set(self, image: bytes, user: UserKey | None = None) -> None:
        """Gives the user, or the caller when none is given, a picture. The Core stores
        the largest centered square of it as a small JPEG.

        :param image: The bytes of a JPEG, PNG, GIF, or WebP file, of at most about 3
            MB.
        :param user: The key of the user to give the picture.
        :raises ValidationError: if the Core cannot use the image, or the user does not
            exist.
        :raises AccessDenied: if the caller may not change the user's avatar.
        """
        self._client.send(
            "/avatar/set", _SetRequest(subject=_subject(user), image=image), Empty
        )

    def remove(self, user: UserKey | None = None) -> None:
        """Takes the picture of the user, or of the caller when none is given, away.
        The Console then shows the user's initials.

        :param user: The key of the user whose picture to remove.
        :raises ValidationError: if the user does not exist.
        :raises AccessDenied: if the caller may not change the user's avatar.
        """
        self._client.send(
            "/avatar/remove", _RemoveRequest(subject=_subject(user)), Empty
        )

    def reset(self, user: UserKey | None = None) -> None:
        """Deletes the avatar of the user, or of the caller when none is given. The
        user's next login through a provider then copies the provider's picture. Does
        nothing for a user with no avatar.

        :param user: The key of the user whose avatar to delete.
        :raises AccessDenied: if the caller may not change the user's avatar.
        """
        self._client.send("/avatar/reset", _ResetRequest(subject=_subject(user)), Empty)

    def retrieve(self, users: list[UserKey] | None = None) -> list[Avatar]:
        """Reads the caller's avatar, or those of the given users. Leaves out a user
        with no avatar.

        :param users: The keys of the users whose avatars to read.
        :raises AccessDenied: if the caller may not retrieve one of the users.
        """
        # The Core reads an empty list as the caller.
        if users is not None and len(users) == 0:
            return []
        return self._client.send(
            "/avatar/retrieve",
            _RetrieveRequest(subjects=[resource_id(u) for u in users or []]),
            _RetrieveResponse,
        ).avatars
