#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager, suppress
from typing import Any

from freighter import EOF, AsyncStream
from synnax.exceptions import ValidationError

# _MAX_DOWNSAMPLE_FACTOR is the largest factor the Core accepts. The wire field is an
# unsigned 32-bit integer, so an out-of-range value would be reinterpreted rather than
# rejected by the server.
_MAX_DOWNSAMPLE_FACTOR = 2**32 - 1


def validate_downsample_factor(factor: int) -> None:
    """Raises ValidationError if factor is outside the range the Core accepts."""
    if factor < 0 or factor > _MAX_DOWNSAMPLE_FACTOR:
        raise ValidationError(
            f"downsample_factor must be between 0 and {_MAX_DOWNSAMPLE_FACTOR}, "
            f"got {factor}"
        )


async def drop(stream: AsyncStream[Any, Any]) -> None:
    """Closes the connection of the stream with no wait for the closing handshake, which
    a Core that does not answer makes long.
    """
    with suppress(TimeoutError):
        async with asyncio.timeout(0):
            await stream.close()


@asynccontextmanager
async def drop_on_failure(stream: AsyncStream[Any, Any]) -> AsyncGenerator[None]:
    """Drops the stream when the body raises or is canceled."""
    try:
        yield
    except BaseException:
        await drop(stream)
        raise


async def drain(stream: AsyncStream[Any, Any], reading: asyncio.Lock) -> None:
    """Closes the sending end of the stream, then reads until the Core ends it.

    :param reading: The lock that the one task that reads the stream holds.
    """
    with suppress(EOF):
        await stream.close_send()
        async with reading:
            while True:
                await stream.receive()
