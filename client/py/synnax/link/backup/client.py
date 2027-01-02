#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence

from pydantic import BaseModel

from freighter import Empty, FileTransport, UnaryClient
from synnax.link.backup.types_gen import Backup, Key
from synnax.util import check_backup_path
from x.fs import FilePath


class _RetrieveResponse(BaseModel):
    backups: list[Backup]


class _DeleteRequest(BaseModel):
    backups: list[Key]


class Client:
    """Lists, downloads, and deletes the backups that this Core keeps of the Cores that
    its links lead to. It makes them for each link with ``backups``."""

    _client: UnaryClient
    _file_transport: FileTransport

    def __init__(self, client: UnaryClient, file_transport: FileTransport) -> None:
        self._client = client
        self._file_transport = file_transport

    def retrieve(self) -> list[Backup]:
        """Lists the backups of every linked Core, those of one Core together and the
        oldest first. A backup stays when its link is deleted or keeps no more backups.
        Another link to the same Core then deletes those over its own number to keep.

        :raises AccessDenied: If the caller lacks permission to retrieve backups.
        """
        return self._client.send(
            "/link/backup/retrieve", Empty(), _RetrieveResponse
        ).backups

    def download(self, backup: Key, dest: FilePath) -> None:
        """Downloads a backup, and writes it to dest as a tar archive. It holds the
        password hashes and the encrypted secrets of the linked Core, so keep it as safe
        as that Core itself. Keep a copy of the ``secrets.key`` file of that Core too.
        The backup does not hold it, and without it a restore clears the secret values
        and the passwords.

        :param backup: The backup to download, such as one that retrieve returns.
        :param dest: The path to write the archive to. It must have a ``.tar``
            extension. The write is atomic: a failure leaves an existing dest as it was.
        :raises ValueError: If dest does not end in ``.tar``.
        :raises AccessDenied: If the caller lacks create on the built-in resource
            ``link_backup``, or calls through a link. The right to back up this Core is
            not enough.
        :raises NotFoundError: If this Core keeps no such backup.
        """
        check_backup_path(dest)
        self._file_transport.download("/link/backup/download", _key(backup), dest=dest)

    def delete(self, backups: Key | Sequence[Key]) -> None:
        """Deletes backups, and ignores those that do not exist. When the newest backup
        of a Core goes, its link makes a new one within a minute.

        :param backups: The backup to delete, or a list of them, such as the one that
            retrieve returns.
        :raises AccessDenied: If the caller lacks permission to delete backups.
        """
        if isinstance(backups, Key):
            backups = [backups]
        self._client.send(
            "/link/backup/delete",
            _DeleteRequest(backups=[_key(b) for b in backups]),
            Empty,
        )


def _key(backup: Key) -> Key:
    return Key(core=backup.core, time=backup.time)
