#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import base64
import threading
import warnings
from contextvars import ContextVar
from uuid import UUID

from pydantic import BaseModel, Field

from freighter import (
    AsyncMiddleware,
    AsyncNext,
    Context,
    Empty,
    Middleware,
    Next,
    UnaryClient,
)
from synnax import resource
from synnax.auth import apikey, oidc, password, session
from synnax.auth.types_gen import APIKeyProof, PasswordProof, Proof, Session
from synnax.exceptions import (
    AuthError,
    Busy,
    ExpiredToken,
    InvalidToken,
    PasswordChanged,
    SessionEnded,
    SessionRevoked,
)
from synnax.user.types_gen import User
from synnax.version import VERSION
from x.sensitive import SensitiveModel

_API_KEY_PREFIX = "syk_"


def api_key_id(token: str) -> UUID:
    """Returns the key of the API key record that token belongs to.

    :raises InvalidToken: if token is not an API key.
    """
    if not token.startswith(_API_KEY_PREFIX):
        raise InvalidToken("not an API key")
    body = token.removeprefix(_API_KEY_PREFIX)
    try:
        raw = base64.urlsafe_b64decode(body + "=" * (-len(body) % 4))
    except ValueError as e:
        raise InvalidToken("malformed API key") from e
    if len(raw) != 48:
        raise InvalidToken("malformed API key")
    return UUID(bytes=raw[:16])


class _MethodsResponse(BaseModel):
    methods: list[str]


class _SessionCreateRequest(SensitiveModel):
    proof: Proof = Field(repr=False)
    client: str


class _SessionCreateResponse(SensitiveModel):
    token: str = Field(repr=False)
    session: Session
    user: User | None = None


class _SessionRenewResponse(BaseModel):
    session: Session
    user: User | None = None


class _APIKeyRotateRequest(SensitiveModel):
    token: str = Field(repr=False)


class _APIKeyRotateResponse(SensitiveModel):
    token: str = Field(repr=False)
    key: apikey.APIKey


class _ResetCredentialsRequest(SensitiveModel):
    user: UUID
    password: str = Field("", repr=False)


_METHODS_ENDPOINT = "/auth/methods"
_RESET_CREDENTIALS_ENDPOINT = "/auth/credentials/reset"
_SESSION_CREATE_ENDPOINT = "/auth/session/create"
_SESSION_RENEW_ENDPOINT = "/auth/session/renew"
_API_KEY_ROTATE_ENDPOINT = "/auth/api-key/rotate"

_AUTHORIZATION_HEADER = "Authorization"
_RETRY_ON_ERRORS = (InvalidToken, ExpiredToken, SessionEnded)
_MAX_RETRIES = 3
# A person ended the session, so only a person may open the next one with a password.
_REVOKED_ERRORS = (SessionRevoked, PasswordChanged)
_TOKEN_PREFIX = "Bearer "


class Client:
    """Logs in with a proof, holds the session, and attaches its token to every
    request.
    """

    client: UnaryClient
    proof: Proof
    token: str
    session: Session | None
    user: User | None
    authenticated: bool

    def __init__(
        self,
        *,
        transport: UnaryClient,
        proof: Proof,
        name: str = "",
    ) -> None:
        self.client = transport
        self._name = name
        self.proof = proof
        self.token = ""
        self.session = None
        self.user = None
        self.authenticated = False
        # Why the Core revoked the session, until authenticate opens another.
        self._revocation: AuthError | None = None
        self._login_lock = threading.RLock()
        # Passwords besides the proof's that the Core may hold, because the answers to
        # the changes that set them were lost.
        self._unanswered: list[str] = []
        self.api_keys = apikey.Client(transport)
        self.oidc = oidc.Client(transport)
        self.sessions = session.Client(transport)
        self.passwords = password.Client(
            transport,
            on_username=self._on_username,
            on_session=self._on_session,
            on_unanswered=self._on_unanswered,
            hold_logins=self._login_lock,
        )
        # Scoped to the caller's thread or task, so only the logout's own request
        # carries the ended token.
        self._logout_token: ContextVar[str | None] = ContextVar(
            "logout_token", default=None
        )

    def authenticate(self) -> None:
        """Opens a session with the stored proof, also after the Core revoked the last
        one.
        """
        res = self._create_session()
        self._revocation = None
        self.token = res.token
        self.session = res.session
        self.user = res.user
        self.authenticated = True

    def _create_session(self) -> _SessionCreateResponse:
        """Opens a session with the proof, or else with the first unanswered password
        that the Core accepts, which then changes places with the proof's.
        """
        # A busy Core checked no password, so the next login tries them all again.
        try:
            return self._prove(self.proof)
        except Busy:
            raise
        except AuthError:
            if not isinstance(self.proof, PasswordProof):
                raise
            for i, candidate in enumerate(self._unanswered):
                proof = self.proof.model_copy(update={"password": candidate})
                try:
                    res = self._prove(proof)
                except Busy:
                    raise
                except AuthError:
                    continue
                # A change that the Core still applies can end this session later, so
                # the other password stays a candidate.
                self._unanswered[i] = self.proof.password
                self.proof = proof
                return res
            raise

    def _prove(self, proof: Proof) -> _SessionCreateResponse:
        return self.client.send(
            _SESSION_CREATE_ENDPOINT,
            _SessionCreateRequest(
                proof=proof, client=self._name or f"Python client {VERSION}"
            ),
            _SessionCreateResponse,
        )

    def retrieve_methods(self) -> list[str]:
        """Returns the login methods the Core accepts. Needs no session."""
        return self.client.send(_METHODS_ENDPOINT, Empty(), _MethodsResponse).methods

    @property
    def subject(self) -> resource.ID | None:
        """The subject the client logged in as, once logged in."""
        return None if self.session is None else self.session.subject

    def renew(self) -> Session:
        """Reports activity on the session so it does not idle out, and returns the
        session the Core sees.
        """
        res = self.client.send(_SESSION_RENEW_ENDPOINT, Empty(), _SessionRenewResponse)
        self.session = res.session
        self.user = res.user
        return res.session

    def reset_credentials(self, user: UUID, password: str = "") -> None:
        """Gives another user a new password, deletes their API keys, provider links,
        and invites, and ends every session they have.

        :param user: The key of the user.
        :param password: The new password, with 15 to 256 characters. Leave it out for
            a user that has none.
        :raises AccessDenied: if the caller may not update and delete the user.
        :raises NotFoundError: if the user does not exist.
        :raises ValidationError: if the user is the caller, if the password is missing
            for a user that has one or given for a user that has none, or if it breaks
            the password rules.
        """
        self.client.send(
            _RESET_CREDENTIALS_ENDPOINT,
            _ResetCredentialsRequest(user=user, password=password),
            Empty,
        )

    def rotate_api_key(self) -> tuple[str, apikey.APIKey]:
        """Gives the API key that the client logged in with a new secret. The session
        stays open, and later logins use the new token. The old token logs in until the
        new token does. The key lasts as long as it did before, at most the Core's
        lifetime limit.

        :returns: the new token, the only copy of the new secret, and the key.
        :raises ValidationError: if the client did not log in with an API key.
        :raises AuthError: if the key has expired.
        """
        token = self.proof.key if isinstance(self.proof, APIKeyProof) else ""
        res = self.client.send(
            _API_KEY_ROTATE_ENDPOINT,
            _APIKeyRotateRequest(token=token),
            _APIKeyRotateResponse,
        )
        with self._login_lock:
            self.proof = APIKeyProof(key=res.token)
        return res.token, res.key

    def _on_username(self, key: password.Key, username: str) -> None:
        own = self.session is not None and self.session.credential == key
        if own and isinstance(self.proof, PasswordProof):
            self.proof = self.proof.model_copy(update={"username": username})

    def _on_session(self, password: str, token: str, session: Session) -> None:
        if isinstance(self.proof, PasswordProof):
            self.proof = self.proof.model_copy(update={"password": password})
        self._unanswered.clear()
        self._revocation = None
        self.token = token
        self.session = session
        self.authenticated = True

    def _on_unanswered(self, password: str, subject: resource.ID | None) -> None:
        own = subject is None or subject == self.subject
        if own and isinstance(self.proof, PasswordProof):
            self._unanswered.append(password)

    def log_out(self) -> None:
        """Ends the client's own session and forgets it. A later request logs in
        again. A session the Core already ended counts as logged out.
        """
        # A login or password change in flight would open a session that this logout
        # never ends.
        with self._login_lock:
            if not self.authenticated or self.session is None:
                return
            key, reset = self.session.key, self._logout_token.set(self.token)
            self.authenticated = False
            self.token = ""
            self.session = None
        try:
            self.sessions.delete(key)
        except _RETRY_ON_ERRORS:
            pass
        finally:
            self._logout_token.reset(reset)

    def logout(self) -> None:
        """Deprecated: use log_out. The next minor release removes it."""
        warnings.warn(
            "auth.Client.logout is deprecated. Use log_out.",
            DeprecationWarning,
            stacklevel=2,
        )
        self.log_out()

    def _forget(self, token: str, err: Exception) -> None:
        """Forgets the session of token. After a revocation, a client without an API
        key does not log in again.
        """
        keyed = isinstance(self.proof, APIKeyProof)
        # An ended stream does not say why, so the retry asks with the same token.
        if isinstance(err, SessionEnded) and not keyed:
            return
        # A failure on an older session must not erase one logged in since.
        with self._login_lock:
            if self.token != token:
                return
            self.authenticated = False
            if isinstance(err, _REVOKED_ERRORS) and not keyed:
                self._revocation = err

    def _log_in(self) -> None:
        """Logs in unless a concurrent renewal already did.

        :raises AuthError: if the Core revoked the last session.
        """
        with self._login_lock:
            if self.authenticated:
                return
            if self._revocation is not None:
                if not self._recover():
                    raise self._revocation.with_traceback(None)
                return
            self.authenticate()

    def _recover(self) -> bool:
        """Logs in with a password whose change got no answer, when the Core ended the
        session for a password change. Tries once, and reports whether it logged in.
        """
        if not isinstance(self._revocation, PasswordChanged) or not self._unanswered:
            return False
        try:
            self.authenticate()
        except Busy:
            raise
        except AuthError:
            # A change still in flight proves the old password, so the Core refuses it.
            self._unanswered.clear()
            return False
        return True

    def _prepare(self, ctx: Context) -> bool:
        """Attaches a logout's token. Reports whether the request needs a session."""
        target = ctx.target.rstrip("/")
        # The Core serves these without a token, so they must not trigger a login.
        if target.endswith((_METHODS_ENDPOINT, _SESSION_CREATE_ENDPOINT)):
            return False
        # A logout ends the session its token belongs to; a dead one must not log in
        # again.
        logout_token = self._logout_token.get()
        if logout_token is not None and target.endswith(session.DELETE_ENDPOINT):
            ctx.set(_AUTHORIZATION_HEADER, _TOKEN_PREFIX + logout_token)
            return False
        return True

    def middleware(self) -> Middleware:
        def attempt(ctx: Context, _next: Next, retries: int) -> Context:
            retry = self._prepare(ctx)
            if retry:
                self._log_in()
                ctx.set(_AUTHORIZATION_HEADER, _TOKEN_PREFIX + self.token)
            sent = self.token
            try:
                return _next(ctx)
            except _RETRY_ON_ERRORS as e:
                if not retry or retries >= _MAX_RETRIES:
                    raise
                self._forget(sent, e)
                return attempt(ctx, _next, retries + 1)

        def mw(ctx: Context, _next: Next) -> Context:
            return attempt(ctx, _next, 0)

        return mw

    def async_middleware(self) -> AsyncMiddleware:
        async def attempt(ctx: Context, _next: AsyncNext, retries: int) -> Context:
            retry = self._prepare(ctx)
            if retry:
                # The login is a blocking request, so it runs off the event loop.
                if not self.authenticated:
                    await asyncio.to_thread(self._log_in)
                ctx.set(_AUTHORIZATION_HEADER, _TOKEN_PREFIX + self.token)
            sent = self.token
            try:
                return await _next(ctx)
            except _RETRY_ON_ERRORS as e:
                if not retry or retries >= _MAX_RETRIES:
                    raise
                # A login can hold the lock that _forget waits on.
                await asyncio.to_thread(self._forget, sent, e)
                return await attempt(ctx, _next, retries + 1)

        async def mw(ctx: Context, _next: AsyncNext) -> Context:
            return await attempt(ctx, _next, 0)

        return mw
