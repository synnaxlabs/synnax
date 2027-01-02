#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Literal

from freighter import FileTransport, RequestTooLarge
from synnax import group, resource
from synnax.exceptions import TooLargeError, _too_large
from x.fs import FilePath

Encoding = Literal["JSON"]
"""The serialization of an exported resource. Only ``"JSON"`` is supported."""


class Client:
    """Imports and exports resources from and to the Core.

    Each call moves exactly one envelope, streamed to or from disk: ``import_`` streams
    a file from disk, and ``export`` streams the response straight into a destination
    file.
    """

    _file_transport: FileTransport

    def __init__(self, file_transport: FileTransport) -> None:
        self._file_transport = file_transport

    def import_(
        self,
        source: FilePath,
        *,
        parent: resource.ID | None = None,
        group: group.Key | None = None,
        rename_if_taken: bool = False,
    ) -> resource.ID:
        """Imports the resource at source and returns its new resource ID.

        The source file's name travels with the request: when the file's contents carry
        no top-level ``name`` field, the Core names the imported resource after the
        file, with the extension stripped. A ``name`` in the file always wins.

        A file from v0.62 or older names its channels by key. The Core keeps a key only
        when it had that channel in v0.62, leaves each other link empty, and stores a
        status that lists them all. To see and pick the channels first, plan
        ``synnax.impact.import_file``.

        :param source: a file path streamed from disk.
        :param parent: the resource to create the imported resource under, such as the
            project of a project item. The Core creates the resource and its parent
            relationship in a single transaction, so a parenting failure rolls the
            import back. Symbols take no parent.
        :param group: the group to put the imported resource in, if any.
        :param rename_if_taken: whether a resource whose name is taken gets the first
            free number, such as ``"Overview (1)"``. When False, a taken name raises a
            ValidationError.
        :returns: the new resource's resource ID.
        :raises TooLargeError: If the client, the Core or a proxy refuses the file
            because of its size.
        """
        params: dict[str, object] = {"rename_if_taken": rename_if_taken}
        if parent is not None:
            params["parent"] = str(parent)
        if group is not None:
            params["group"] = str(group)
        try:
            return self._file_transport.upload(
                "/imex/import", source, resource.ID, params=params
            )
        except RequestTooLarge as e:
            raise TooLargeError(_too_large("file", e)) from e

    def export(self, id: resource.ID, dest: FilePath) -> None:
        """Exports the resource identified by id, streaming it into dest.

        The response body is streamed straight into dest — the on-disk format is driven
        by the destination's extension.

        :param id: the resource ID of the resource to export.
        :param dest: a file path to stream the response body into.
        """
        self._file_transport.download("/imex/export", id, dest=dest)
