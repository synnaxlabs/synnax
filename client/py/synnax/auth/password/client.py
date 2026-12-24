#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable, Iterator
from contextlib import AbstractContextManager, nullcontext
from typing import Any, override

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax import resource
from synnax.auth.password.actions_gen import (
    Action,
    SetUsernamePayload,
    set_username,
)
from synnax.auth.password.types_gen import Key, Password, Plaintext
from synnax.auth.types_gen import Session
from synnax.exceptions import AuthError, NotFoundError, ValidationError
from synnax.util import DispatchRequest
from x.sensitive import SensitiveModel


class _NewPassword(SensitiveModel, Plaintext):
    """Holds a password to set, and keeps it out of its repr."""

    @override
    def __repr_args__(self) -> Iterator[tuple[str | None, Any]]:
        return (arg for arg in super().__repr_args__() if arg[0] != "password")


class _CreateRequest(_NewPassword, SetUsernamePayload):
    subject: resource.ID | None = None


class _SetRequest(_NewPassword):
    subject: resource.ID | None = None
    current_password: str | None = Field(default=None, repr=False)


class _SetResponse(SensitiveModel):
    token: str = Field(repr=False)
    session: Session | None = None


class _RetrieveRequest(BaseModel):
    subjects: list[resource.ID] = []
    usernames: list[str] = []


class _RetrieveResponse(BaseModel):
    passwords: list[Password] = []


_CREATE_ENDPOINT = "/auth/password/create"
_SET_ENDPOINT = "/auth/password/set"
_RETRIEVE_ENDPOINT = "/auth/password/retrieve"
_DISPATCH_ENDPOINT = "/auth/password/dispatch"

UsernameHandler = Callable[[Key, str], None]
"""Receives each username change the Core accepts, with the key of the password."""

SessionHandler = Callable[[str, str, Session], None]
"""Receives the password the caller set for itself, then the token and the session that
the Core opened to replace the caller's own."""

UnansweredHandler = Callable[[str, resource.ID | None], None]
"""Receives a password that the Core may or may not have set, since its answer was lost,
with the subject the caller gave. No subject means the caller."""

# The answers that say the Core did not set the password.
_REFUSALS = (AuthError, NotFoundError, ValidationError)


class Client:
    """Creates, sets, lists, and changes passwords."""

    _client: UnaryClient
    _on_username: UsernameHandler
    _on_session: SessionHandler
    _on_unanswered: UnansweredHandler
    _hold_logins: AbstractContextManager[object]

    def __init__(
        self,
        transport: UnaryClient,
        on_username: UsernameHandler = lambda _key, _username: None,
        on_session: SessionHandler = lambda _password, _token, _session: None,
        on_unanswered: UnansweredHandler = lambda _password, _subject: None,
        hold_logins: AbstractContextManager[object] | None = None,
    ) -> None:
        """
        :param hold_logins: Keeps other threads from logging in while it is held. The
            thread that holds it can still log in.
        """
        self._client = transport
        self._on_username = on_username
        self._on_session = on_session
        self._on_unanswered = on_unanswered
        self._hold_logins = nullcontext() if hold_logins is None else hold_logins

    def create(
        self, username: str, password: str, subject: resource.ID | None = None
    ) -> None:
        """Gives the subject, or the caller when none is given, its first password.

        :param username: The username to log in with.
        :param password: The password, with 15 to 256 characters.
        :param subject: The user to give the password.
        :raises AuthError: if another user or the Core's root user has the username,
            or the subject already has a password.
        :raises AccessDenied: if the caller may not create and update the subject.
        :raises NotFoundError: if the subject does not exist.
        :raises ValidationError: if the username breaks the username rule of the Core,
            or the password is too common.
        :raises pydantic.ValidationError: if the username is empty, has more than 64
            characters, or holds a space, a control character, or an invisible
            character, or if the password does not have 15 to 256 characters.
        """
        self._client.send(
            _CREATE_ENDPOINT,
            _CreateRequest(subject=subject, username=username, password=password),
            Empty,
        )

    def set(
        self,
        password: str,
        subject: resource.ID | None = None,
        current_password: str | None = None,
    ) -> None:
        """Sets the password of the subject, or of the caller when none is given, and
        ends every session the old password opened. When that ends the client's own
        session, the client switches to the session the Core opens in its place. When
        the answer of the Core is lost, the client logs in with whichever of the two
        passwords the Core accepts.

        :param password: The new password, with 15 to 256 characters.
        :param subject: The user whose password to set.
        :param current_password: The caller's current password. Required when the
            caller sets its own.
        :raises AuthError: if the caller sets its own password with a wrong current
            one.
        :raises AccessDenied: if the caller may not update the subject.
        :raises NotFoundError: if the subject has no password.
        :raises ValidationError: if the caller sets its own without the current one, or
            the new password is too common.
        :raises pydantic.ValidationError: if the password does not have 15 to 256
            characters.
        :raises Unreachable: if the connection fails. The Core may have set the
            password.
        :raises Timeout: if the Core does not answer in time. It may have set the
            password.
        """
        req = _SetRequest(
            subject=subject, password=password, current_password=current_password
        )
        # A login with the old password fails once the Core has the new one.
        with self._hold_logins:
            try:
                res = self._client.send(_SET_ENDPOINT, req, _SetResponse)
            except _REFUSALS:
                raise
            except BaseException:
                self._on_unanswered(password, subject)
                raise
            if res.session is not None:
                self._on_session(password, res.token, res.session)

    def retrieve(
        self,
        subjects: list[resource.ID] | None = None,
        usernames: list[str] | None = None,
    ) -> list[Password]:
        """Lists the caller's password, or those of the given subjects or usernames
        when the caller may retrieve their subjects. Unknown subjects and usernames
        are ignored.

        :raises AccessDenied: if the caller may not retrieve another subject.
        """
        res = self._client.send(
            _RETRIEVE_ENDPOINT,
            _RetrieveRequest(subjects=subjects or [], usernames=usernames or []),
            _RetrieveResponse,
        )
        return res.passwords

    def change_username(self, subject: resource.ID, username: str) -> None:
        """Changes the username of the subject's password, as dispatch does.

        :raises NotFoundError: if the subject has no password.
        :raises AuthError: if another user holds the username.
        :raises AccessDenied: if the caller may not retrieve or update the subject.
        :raises ValidationError: if the username breaks the username rule of the Core.
        :raises pydantic.ValidationError: if the username is empty, has more than 64
            characters, or holds a space, a control character, or an invisible
            character.
        """
        passwords = self.retrieve(subjects=[subject])
        if len(passwords) == 0:
            raise NotFoundError(f"{subject} has no password")
        self.dispatch(
            passwords[0].key, set_username(SetUsernamePayload(username=username))
        )

    def dispatch(self, key: Key, *actions: Action) -> None:
        """Applies the actions in order to the password with the given key. Sessions
        stay open. When the client logged in with the password, it logs in again under
        the new username.

        :raises AuthError: if another user holds the username that the actions set.
        :raises AccessDenied: if the caller may not update the password's user.
        :raises NotFoundError: if no password has the key.
        :raises ValidationError: if an action sets a username that breaks the
            username rule of the Core.
        """
        self._client.send(
            _DISPATCH_ENDPOINT,
            DispatchRequest[Key, Action](key=key, actions=list(actions)),
            Empty,
        )
        for action in actions:
            self._on_username(key, action.set_username.username)
