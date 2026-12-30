#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import logging
import threading
from collections.abc import Callable

from synnax.auth import apikey
from synnax.auth.client import Client, api_key_id
from synnax.auth.types_gen import APIKeyProof
from synnax.exceptions import AuthError, Busy, NotFoundError, ValidationError
from synnax.telem import CrudeTimeSpan, TimeSpan, Timestamp

_logger = logging.getLogger(__name__)

DEFAULT_RENEW_LEAD = 0.2
_DOCS = (
    "https://docs.synnaxlabs.com/reference/client/connect"
    "#renew-an-api-key-before-it-expires"
)


class _Stopped(Exception):
    """Ends a rotation whose token could not be saved before the renewer stopped."""


class APIKeyRenewer:
    """Rotates the API key of a client before the key expires, on its own thread, from
    start until stop. Does nothing for a client that logged in with a password.
    """

    def __init__(
        self,
        client: Client,
        *,
        save: Callable[[str], object] | None = None,
        renew_lead: float = DEFAULT_RENEW_LEAD,
        retry_base_interval: CrudeTimeSpan = TimeSpan.SECOND * 10,
        retry_max_interval: CrudeTimeSpan = TimeSpan.MINUTE * 10,
    ) -> None:
        """Creates a renewer that is not started.

        :param save: Stores a new token. The client uses the token only after save
            returns, and save runs again when it raises. None means that the renewer
            does not rotate the key, and logs a warning when it is due.
        :param renew_lead: The part of the key's lifetime that is left when the key is
            due.
        :param retry_base_interval: The wait after the first failure. It doubles with
            each failure in a row.
        :param retry_max_interval: The longest wait between attempts.
        :raises ValidationError: If renew_lead is not greater than 0 and less than 1.
        """
        if not 0 < renew_lead < 1:
            raise ValidationError(
                "the API key renew lead must be greater than 0 and less than 1"
            )
        self._client = client
        self._save = save
        self._renew_lead = renew_lead
        self._retry_base = TimeSpan.from_seconds(retry_base_interval)
        self._retry_max = TimeSpan.from_seconds(retry_max_interval)
        # How far this host's clock is ahead of the Core's, by the last rotation.
        # Without it, a host clock far ahead would find each new key due at once.
        self._clock_skew = 0
        self._stop_event = threading.Event()
        self._thread: threading.Thread | None = None

    def start(self) -> None:
        """Starts renewal. Call it once, when the client can send requests."""
        if isinstance(self._client.proof, APIKeyProof):
            self._thread = threading.Thread(
                target=self._run, name="synnax-api-key", daemon=True
            )
            self._thread.start()

    def stop(self) -> None:
        """Stops renewal and waits for a request or save in flight. Idempotent."""
        self._stop_event.set()
        # A save, or a finalizer that the garbage collector runs, can call stop on the
        # renewer's own thread, and a thread cannot join itself.
        if self._thread is not None and threading.current_thread() is not self._thread:
            self._thread.join()

    def _run(self) -> None:
        try:
            self._renew()
        except _Stopped:
            pass
        except AuthError as e:
            _logger.error(
                "Stopped the renewal of the API key, because the Core refused the "
                "key: %s. The key expired, was deleted, or was rotated by another "
                "client.",
                e,
            )

    def _renew(self) -> None:
        key = self._retry("retrieve the API key", self._retrieve)
        while key.expires != Timestamp.MAX:
            if self._wait_until_due(key):
                # Another client can have rotated the key during the wait.
                key = self._retry("retrieve the API key", self._retrieve)
            elif self._save is None:
                _logger.warning(
                    "The API key %r expires at %s. The Core then ends the session of "
                    "this client and closes its streams. To keep them open, see %s",
                    key.name,
                    key.expires,
                    _DOCS,
                )
                return
            else:
                key = self._retry("rotate the API key", self._rotate)
                _logger.info(
                    "Rotated the API key %r. It expires at %s.", key.name, key.expires
                )

    def _wait_until_due(self, key: apikey.APIKey) -> bool:
        """Waits until the key is due. Reports whether it had to wait."""
        lifetime = int(key.expires) - int(key.created)
        due = int(key.expires) - int(lifetime * self._renew_lead)
        waited = False
        while (left := self._until(due)) > 0:
            # Windows refuses a wait of more than 49 days.
            self._wait(min(left, TimeSpan.DAY))
            waited = True
        return waited

    def _until(self, time: int) -> TimeSpan:
        return TimeSpan(time - (int(Timestamp.now()) - self._clock_skew))

    def _wait(self, span: TimeSpan) -> None:
        if self._stop_event.wait(span.seconds):
            raise _Stopped

    def _retry[T](
        self, action: str, attempt: Callable[[], T], *, retry_auth: bool = False
    ) -> T:
        """Runs attempt until it succeeds, with a longer wait after each failure.

        :raises AuthError: If attempt raises one and retry_auth is False. A busy Core
            has not refused the key, so that attempt runs again.
        :raises _Stopped: If the renewer stops first.
        """
        interval = self._retry_base
        while not self._stop_event.is_set():
            try:
                return attempt()
            except _Stopped:
                raise
            except Exception as e:
                refused = isinstance(e, AuthError) and not isinstance(e, Busy)
                if refused and not retry_auth:
                    raise
                _logger.warning("Failed to %s, trying again: %s", action, e)
            self._wait(interval)
            interval = min(interval * 2, self._retry_max)
        raise _Stopped

    def _retrieve(self) -> apikey.APIKey:
        assert isinstance(self._client.proof, APIKeyProof)
        own = api_key_id(self._client.proof.key)
        for key in self._client.api_keys.retrieve():
            if key.key == own:
                return key
        raise NotFoundError("the API key of this client was not found")

    def _rotate(self) -> apikey.APIKey:
        rotated_at = 0

        def save(token: str) -> None:
            # Before the save, because its retries can take longer than the skew.
            nonlocal rotated_at
            rotated_at = int(Timestamp.now())
            self._save_rotated(token)

        _, key = self._client.rotate_api_key(save)
        self._clock_skew = rotated_at - int(key.created)
        return key

    def _save_rotated(self, token: str) -> None:
        save = self._save
        assert save is not None
        # A save that sends a request of its own says nothing about this client's key.
        self._retry("save the rotated API key", lambda: save(token), retry_auth=True)
