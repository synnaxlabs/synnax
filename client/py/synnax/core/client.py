#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
from pathlib import Path

from pydantic import BaseModel

from freighter import Empty, FileTransport, UnaryClient
from x.fs import FilePath


class _RenameRequest(BaseModel):
    name: str


class Client:
    """Client for the name and the backup of a Synnax Core."""

    _client: UnaryClient
    _file_transport: FileTransport

    def __init__(self, client: UnaryClient, file_transport: FileTransport) -> None:
        self._client = client
        self._file_transport = file_transport

    def rename(self, name: str) -> None:
        """Gives the Core a name, in place of any that it holds. Each client reads it
        from its connection state on the next check. Anyone who can reach the Core sees
        the name before a login, so do not put a secret in it.

        :param name: The new name.
        :raises ValidationError: If the name is empty or longer than 256 characters.
        :raises AccessDenied: If the caller lacks permission to name the Core.
        """
        self._client.send("/core/rename", _RenameRequest(name=name), Empty)

    def download_backup(self, dest: FilePath) -> None:
        """Makes a backup of the metadata of the Core, and writes it to dest as a tar
        archive. The backup holds every record, but no telemetry, and the Core stays in
        use. It holds the password hashes and the encrypted secrets of the Core, so keep
        it as safe as the Core itself. To use it again, a Core also needs the
        ``secrets.key`` file, which the backup does not hold.

        :param dest: The path to write the archive to. It must have a ``.tar``
            extension. The write is atomic: a failure leaves an existing dest as it was.
        :raises ValueError: If dest does not end in ``.tar``.
        :raises AccessDenied: If the caller lacks permission to create a backup.
        :raises DiskFullError: If the disk of the Core has no room for a backup.
        """
        if Path(dest).suffix.lower() != ".tar":
            raise ValueError(
                f"the path of a backup must end in .tar, not {os.fspath(dest)!r}"
            )
        self._file_transport.download("/core/backup", Empty(), dest=dest)
