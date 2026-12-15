#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from contextlib import AbstractContextManager, nullcontext

from pydantic import BaseModel

from freighter import Empty, UnaryClient
from synnax import resource
from synnax.auth.password.actions_gen import Action
from synnax.auth.password.types_gen import Key, Password
from synnax.auth.types_gen import Session
from synnax.util import DispatchRequest


class _CreateRequest(BaseModel):
    subject: resource.ID | None = None
    username: str
    password: str


class _SetRequest(BaseModel):
    subject: resource.ID | None = None
    password: str
    current_password: str | None = None


class _SetResponse(BaseModel):
    token: str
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


class Client:
    """Creates, sets, lists, and changes passwords."""

    _client: UnaryClient
    _on_username: UsernameHandler
    _on_session: SessionHandler
    _hold_logins: AbstractContextManager[object]

    def __init__(
        self,
        transport: UnaryClient,
        on_username: UsernameHandler = lambda _key, _username: None,
        on_session: SessionHandler = lambda _password, _token, _session: None,
        hold_logins: AbstractContextManager[object] | None = None,
    ) -> None:
        """
        :param hold_logins: Keeps other threads from logging in while it is held. The
            thread that holds it can still log in.
        """
        self._client = transport
        self._on_username = on_username
        self._on_session = on_session
        self._hold_logins = nullcontext() if hold_logins is None else hold_logins

    def create(
        self, username: str, password: str, subject: resource.ID | None = None
    ) -> None:
        """Gives the subject, or the caller when none is given, its first password.

        :raises AuthError: if another user holds the username.
        :raises AccessDenied: if the caller may not create and update the subject.
        :raises NotFoundError: if the subject does not exist.
        :raises ValidationError: if the username or password is empty, or the subject
            already has a password.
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
        session, the client switches to the session the Core opens in its place.

        :param password: The new password.
        :param subject: The user whose password to set.
        :param current_password: The caller's current password. Required when the
            caller sets its own.
        :raises AuthError: if the caller sets its own password with a wrong or missing
            current one.
        :raises AccessDenied: if the caller may not update the subject.
        :raises NotFoundError: if the subject has no password.
        :raises ValidationError: if the password is empty.
        """
        # A login with the old password fails once the Core has the new one.
        with self._hold_logins:
            res = self._client.send(
                _SET_ENDPOINT,
                _SetRequest(
                    subject=subject,
                    password=password,
                    current_password=current_password,
                ),
                _SetResponse,
            )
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

    def dispatch(self, key: Key, *actions: Action) -> None:
        """Applies the actions in order to the password with the given key. Sessions
        stay open. When the client logged in with the password, it logs in again under
        the new username.

        :raises AuthError: if another user holds the username that the actions set.
        :raises AccessDenied: if the caller may not update the password's user.
        :raises NotFoundError: if no password has the key.
        :raises ValidationError: if an action sets an empty username.
        """
        self._client.send(
            _DISPATCH_ENDPOINT,
            DispatchRequest[Key, Action](key=key, actions=list(actions)),
            Empty,
        )
        for action in actions:
            self._on_username(key, action.set_username.username)
