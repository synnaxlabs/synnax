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
from x.codec import Bytes


class _SetRequest(BaseModel):
    subject: resource.ID | None = None
    image: Bytes


class _RemoveRequest(BaseModel):
    subject: resource.ID | None = None


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []


class _RetrieveResponse(BaseModel):
    avatars: list[Avatar] = []


class Client:
    """Uploads, removes, and reads the pictures of users."""

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    def set(self, image: bytes, subject: resource.ID | None = None) -> None:
        """Gives the subject, or the caller when none is given, a picture. The Core
        stores the largest centered square of it as a small JPEG.

        :param image: The bytes of a JPEG, PNG, GIF, or WebP file, of at most about 3
            MB.
        :param subject: The user to give the picture.
        :raises ValidationError: if the Core cannot use the image, or the subject is
            not a user that exists.
        :raises AccessDenied: if the caller may not change the subject's avatar.
        """
        self._client.send(
            "/avatar/set", _SetRequest(subject=subject, image=image), Empty
        )

    def remove(self, subject: resource.ID | None = None) -> None:
        """Takes the picture of the subject, or of the caller when none is given, away.
        The Console then shows the user's initials.

        :param subject: The user whose picture to remove.
        :raises ValidationError: if the subject is not a user that exists.
        :raises AccessDenied: if the caller may not change the subject's avatar.
        """
        self._client.send("/avatar/remove", _RemoveRequest(subject=subject), Empty)

    def retrieve(self, subjects: list[resource.ID] | None = None) -> list[Avatar]:
        """Reads the caller's avatar, or those of the given subjects. Leaves out a
        subject with no avatar.

        :param subjects: The users whose avatars to read.
        :raises AccessDenied: if the caller may not retrieve one of the subjects.
        """
        # The Core reads an empty list as the caller.
        if subjects is not None and len(subjects) == 0:
            return []
        return self._client.send(
            "/avatar/retrieve",
            _RetrieveRequest(subjects=subjects or []),
            _RetrieveResponse,
        ).avatars
