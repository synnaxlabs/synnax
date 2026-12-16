#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from collections.abc import Iterator, Mapping
from contextlib import AbstractContextManager
from typing import Protocol

from freighter.transport import RQ, RS, Transport
from x.fs import FilePath

__all__ = ["FileTransport"]


class FileTransport(Transport, Protocol):
    """Protocol for streaming files to and from a server when a payload could be too
    large to buffer in memory.

    The request or response body is streamed to or from disk, and any wire-format
    metadata is inferred from the file path (e.g., from its extension), unless an
    upload names its content type.
    """

    def upload(
        self,
        target: str,
        req: FilePath,
        res_t: type[RS],
        *,
        params: Mapping[str, object] | None = None,
        content_type: str | None = None,
    ) -> RS:
        """Streams the file at req to target and decodes the response into res_t.

        The contents of req are streamed from disk as the request body. Its wire format
        is content_type, or for None the one inferred from the path's extension. The
        file's base name accompanies the request as the file_name key of the request
        params.

        :param target: the target address of the server.
        :param req: a file path streamed from disk as the request body.
        :param res_t: the expected response payload type.
        :param params: request params carrying per-transfer metadata out-of-band, since
            the body is the raw file bytes. Keys are the bare param names, and values
            are JSON values — the transport handles how they travel on the wire.
        :param content_type: the media type of the request body, for a target that
            takes one format whatever the path's extension.
        :returns: the response returned by the server.
        :raises Unreachable: when the target cannot be reached.
        :raises Timeout: when the target sends no response within the timeout.
        :raises RequestTooLarge: when the file is larger than the target takes.
        :raises Exception: any error returned by the server.
        """
        ...

    def download(self, target: str, req: RQ, *, dest: FilePath) -> None:
        """Sends req to target and streams the response body into dest.

        The response body is streamed straight into dest as it arrives — the on-disk
        format is driven by the destination's extension.

        :param target: the target address of the server.
        :param req: the typed request payload.
        :param dest: file path to stream the response body into.
        :raises Unreachable: when the target cannot be reached.
        :raises Timeout: when the target sends no response within the timeout.
        :raises Exception: any error returned by the server.
        """
        ...

    def stream(
        self, target: str, req: RQ, *, accept: str
    ) -> AbstractContextManager[Iterator[bytes]]:
        """Sends req to target on entering the returned context, which yields the
        response body in chunks as it arrives. Leaving the context releases the
        connection, whether or not the body was read.

        :param target: the target address of the server.
        :param req: the typed request payload.
        :param accept: the content type to ask the server to encode the body in.
        :returns: a context manager over the response body, in arbitrarily sized
            chunks.
        :raises Unreachable: when the target cannot be reached.
        :raises Timeout: when the target sends no response within the timeout.
        :raises Exception: any error returned by the server.
        """
        ...
