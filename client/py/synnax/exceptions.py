#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from dataclasses import dataclass
from functools import partial
from typing import Any, Literal

import freighter
from x.exceptions import Error, ExceptionPayload, Provider, Registry

_FREIGHTER_EXCEPTION_PREFIX = "sy."


class ConfigurationError(Error):
    """Raised when a configuration error occurs."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "configuration"


class ValidationError(Error):
    """Raised when a validation error occurs."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "validation"


class ControlError(Error):
    """Raised when a control error occurs."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "control"


class UnauthorizedError(ControlError):
    """Raised when an entity attempts to access or modify information it is not
    allowed.
    """

    TYPE = ControlError.TYPE + ".unauthorized"


class AuthError(Error):
    """Raised when an authentication error occurs."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "auth"


class InvalidCredentials(AuthError):
    """Raised when the Core rejects the username and password, or the API key, of a
    login.
    """

    TYPE = AuthError.TYPE + ".invalid-credentials"


class InvalidToken(AuthError):
    """Raised when an invalid token is provided."""

    TYPE = AuthError.TYPE + ".invalid_token"


class SessionRevoked(InvalidToken):
    """Raised when a person ended the session. A client with a username and password
    does not log in again by itself.
    """

    TYPE = InvalidToken.TYPE + ".session_revoked"


class PasswordChanged(InvalidToken):
    """Raised when the session ended because the password that opened it changed. A
    client with a username and password does not log in again by itself.
    """

    TYPE = InvalidToken.TYPE + ".password_changed"


class ExpiredToken(AuthError):
    """Raised when a token has expired."""

    TYPE = AuthError.TYPE + ".expired_token"


class UserDisabled(AuthError):
    """Raised when a right proof belongs to a user that an administrator disabled."""

    TYPE = AuthError.TYPE + ".user_disabled"


class SessionEnded(AuthError):
    """Raised when the session a request or stream used has ended."""

    TYPE = AuthError.TYPE + ".session_ended"


class AccessDenied(AuthError):
    """Raised when a user does not have permission to perform an action."""

    TYPE = AuthError.TYPE + ".access_denied"


class Busy(AuthError):
    """Raised when the Core runs too many password checks at once to check another.
    The credentials are not rejected, so the caller can try again later.
    """

    TYPE = AuthError.TYPE + ".busy"


class LicenseError(Error):
    """Raised when the Core refuses a request over its license."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "license"


class MissingLicense(LicenseError):
    """Raised when no license is active on the Core."""

    TYPE = LicenseError.TYPE + ".missing"


class ExpiredLicense(LicenseError):
    """Raised when the license on the Core no longer applies."""

    TYPE = LicenseError.TYPE + ".expired"


class InvalidLicense(LicenseError):
    """Raised when a license key cannot be verified or is malformed."""

    TYPE = LicenseError.TYPE + ".invalid"


class LicenseFingerprintMismatch(LicenseError):
    """Raised when a license is bound to a different machine."""

    TYPE = LicenseError.TYPE + ".fingerprint"


class LicenseEditionMismatch(LicenseError):
    """Raised when a Desktop license is active on a Core that listens on an address
    other than loopback.
    """

    TYPE = LicenseError.TYPE + ".edition"


class LicenseLimitExceeded(LicenseError):
    """Raised when a channel would exceed the license's channel cap."""

    TYPE = LicenseError.TYPE + ".too_many"


class UnexpectedError(Error):
    """Raised when an unexpected error occurs."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "unexpected"


class QueryError(Error):
    """Raised when a query error occurs, such as an item not found."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "query"


class NotFoundError(QueryError):
    """Raised when a query returns no results."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "query.not_found"


class MultipleFoundError(QueryError):
    """Raised when a query that should return a single result returns multiple."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "query.multiple_results"


class InProgressError(Error):
    """Raised by a keyed create while an earlier create with the same key still runs."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "idempotency.in_progress"


class DiskFullError(Error):
    """Raised by a write that only stores samples while the disk of the Core is full.
    Write the samples again later. A writer that also streams goes on, and its
    commit_result says that samples were not saved.
    """

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "storage.full"


class RouteError(Error):
    """Raised when an API routing error occurs, such as a 404."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "route"
    path: str

    def __init__(self, path: str, *args: Any) -> None:
        super().__init__(*args)
        self.path = path


class TooLargeError(ValidationError):
    """Raised when a request is larger than the Core takes: by the client before it
    sends the request, or for an HTTP 413 from the Core or a proxy on the way.
    """

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "validation.too_large"


class ProviderLinked(ValidationError):
    """Raised when a user already has an account of a provider linked."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "validation.provider_linked"


class AccountLinked(ValidationError):
    """Raised when a provider account is linked to another user."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "validation.account_linked"


class PullFirst(ValidationError):
    """Raised by a commit of a file that both the Core and Git changed after the last
    commit of its unit. A pull shows both changes.
    """

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "validation.pull_first"


class CrossedLinkError(ValidationError):
    """Raised by a write that leaves a link from one project to another, or from a
    global record to a record of a project. Its message names each link.
    """

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "validation.crossed_link"


class GlobalLinkError(CrossedLinkError):
    """Raised by a write that leaves a link from a global record to a record of a
    project.
    """

    TYPE = CrossedLinkError.TYPE + ".global"


def _too_large(
    subject: Literal["change", "file", "unit"], e: freighter.RequestTooLarge
) -> str:
    if e.size is None or e.limit is None:
        return f"the Core or a proxy on the way refused the {subject} as too large"
    if subject == "unit":
        return (
            f"the files of the unit have {e.size:,} bytes when compressed, and one "
            f"request takes at most {e.limit:,}"
        )
    if subject == "change":
        return "the change is larger than the Core takes in one request"
    return f"the file has {e.size:,} bytes, and an import takes at most {e.limit:,}"


@dataclass
class PathError(ValidationError):
    """Raised when a validation error occurs on a specific path."""

    TYPE = _FREIGHTER_EXCEPTION_PREFIX + "validation.path"
    path: list[str]
    error: Exception
    prefix: str
    """The text before the path, such as the name of a file, or an empty string."""
    others: list[Exception]
    """The other errors that the Core sent with this one. Each has a line in the
    message."""

    def __init__(
        self,
        path: str | list[str],
        error: Exception,
        prefix: str = "",
        others: list[Exception] | None = None,
    ):
        if isinstance(path, str):
            path = path.split(".")
        self.path = path
        self.error = error
        self.prefix = prefix
        self.others = others or []
        message = f"{'.'.join(path)}: {error}"
        if prefix:
            message = f"{prefix}: {message}"
        super().__init__("\n".join([message, *map(str, self.others)]))


def _decode(registry: Registry, encoded: ExceptionPayload) -> Exception | None:
    if encoded.type is None:
        return None if encoded.data is None else UnexpectedError(encoded.data)

    if not encoded.type.startswith(_FREIGHTER_EXCEPTION_PREFIX):
        return None

    if encoded.type.startswith(AuthError.TYPE):
        if encoded.type.startswith(InvalidCredentials.TYPE):
            return InvalidCredentials(encoded.data)
        if encoded.type.startswith(SessionRevoked.TYPE):
            return SessionRevoked(encoded.data)
        if encoded.type.startswith(PasswordChanged.TYPE):
            return PasswordChanged(encoded.data)
        if encoded.type.startswith(InvalidToken.TYPE):
            return InvalidToken(encoded.data)
        if encoded.type.startswith(ExpiredToken.TYPE):
            return ExpiredToken(encoded.data)
        if encoded.type.startswith(UserDisabled.TYPE):
            return UserDisabled(encoded.data)
        if encoded.type.startswith(SessionEnded.TYPE):
            return SessionEnded(encoded.data)
        if encoded.type.startswith(AccessDenied.TYPE):
            return AccessDenied(encoded.data)
        if encoded.type.startswith(Busy.TYPE):
            return Busy(encoded.data)
        return AuthError(encoded.data)

    if encoded.type.startswith(UnexpectedError.TYPE):
        return UnexpectedError(encoded.data)

    if encoded.type.startswith(ValidationError.TYPE):
        if encoded.type.startswith(PathError.TYPE):
            if encoded.data is None:
                return UnexpectedError(encoded.data)
            try:
                data = json.loads(encoded.data)
                decoded_err = registry.decode(ExceptionPayload(**data["error"]))
                if decoded_err is None:
                    return UnexpectedError(encoded.data)
                others = [
                    registry.decode(ExceptionPayload(**o))
                    for o in data.get("others", [])
                ]
                return PathError(
                    data["path"],
                    decoded_err,
                    prefix=data.get("prefix", ""),
                    others=[o for o in others if o is not None],
                )
            except Exception as e:
                return UnexpectedError(f"Failed to decode PathError: {e}")
        if encoded.type.startswith(TooLargeError.TYPE):
            return TooLargeError(encoded.data)
        if encoded.type.startswith(ProviderLinked.TYPE):
            return ProviderLinked(encoded.data)
        if encoded.type.startswith(AccountLinked.TYPE):
            return AccountLinked(encoded.data)
        if encoded.type.startswith(PullFirst.TYPE):
            return PullFirst(encoded.data)
        if encoded.type.startswith(GlobalLinkError.TYPE):
            return GlobalLinkError(encoded.data)
        if encoded.type.startswith(CrossedLinkError.TYPE):
            return CrossedLinkError(encoded.data)
        return ValidationError(encoded.data)

    if encoded.type.startswith(QueryError.TYPE):
        if encoded.type.startswith(NotFoundError.TYPE):
            return NotFoundError(encoded.data)
        if encoded.type.startswith(MultipleFoundError.TYPE):
            return MultipleFoundError(encoded.data)
        return QueryError(encoded.data)

    if encoded.type == InProgressError.TYPE:
        return InProgressError(encoded.data)

    if encoded.type == DiskFullError.TYPE:
        return DiskFullError(encoded.data)

    if encoded.type.startswith(RouteError.TYPE):
        if encoded.data is None:
            return UnexpectedError(encoded.data)
        return RouteError(encoded.data)

    if encoded.type.startswith(ControlError.TYPE):
        if encoded.type.startswith(UnauthorizedError.TYPE):
            return UnauthorizedError(encoded.data)
        return ControlError(encoded.data)

    if encoded.type.startswith(LicenseError.TYPE):
        if encoded.type.startswith(MissingLicense.TYPE):
            return MissingLicense(encoded.data)
        if encoded.type.startswith(ExpiredLicense.TYPE):
            return ExpiredLicense(encoded.data)
        if encoded.type.startswith(InvalidLicense.TYPE):
            return InvalidLicense(encoded.data)
        if encoded.type.startswith(LicenseEditionMismatch.TYPE):
            return LicenseEditionMismatch(encoded.data)
        if encoded.type.startswith(LicenseFingerprintMismatch.TYPE):
            return LicenseFingerprintMismatch(encoded.data)
        if encoded.type.startswith(LicenseLimitExceeded.TYPE):
            return LicenseLimitExceeded(encoded.data)
        return LicenseError(encoded.data)

    return UnexpectedError(encoded.data)


def _encode(_: Exception) -> ExceptionPayload | None:
    return None


def create_registry(*providers: Provider) -> Registry:
    """:returns: a registry that decodes the errors of Freighter, of providers, and of
    the Core. Each of providers comes before the Core's provider, which decodes every
    other ``sy.`` type.
    """
    registry = Registry()
    registry.register(freighter.EXCEPTION_PROVIDER)
    for provider in providers:
        registry.register(provider)
    registry.register(Provider(encode=_encode, decode=partial(_decode, registry)))
    return registry
