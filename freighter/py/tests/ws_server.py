#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading
from collections.abc import Callable, Iterator
from contextlib import contextmanager

from websockets.sync.server import ServerConnection, serve

from freighter.url import URL


@contextmanager
def serve_in_thread(
    handler: Callable[[ServerConnection], None], host: str
) -> Iterator[URL]:
    """Serves handler on a free port of host from a background thread, and stops the
    server when the block exits.

    :returns: The URL of the server.
    """
    with serve(handler, host, 0) as server:
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            yield URL(host=host, port=server.socket.getsockname()[1])
        finally:
            server.shutdown()
            thread.join()
