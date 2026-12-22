#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import json

from alamos import NOOP, Instrumentation, trace
from freighter import UnaryClient
from synnax.channel.payload import Key, Lookup, Params, Payload, lookups
from synnax.channel.types_gen import RetrieveRequest, RetrieveResponse, Where
from synnax.exceptions import NotFoundError
from x import filter


def _lookup_where(lookup: Lookup) -> Where:
    if isinstance(lookup, str):
        return Where(path=filter.Set[str](eq=lookup))
    return Where(key=filter.Set[Key](eq=lookup))


def list_where(channels: Params) -> Where | None:
    """Returns the filter that selects the channels at the keys and the paths of
    channels, which the Core reads, or None when channels holds none.
    """
    refs = lookups(channels)
    keys = [r for r in refs if not isinstance(r, str)]
    paths = [r for r in refs if isinstance(r, str)]
    by_key = Where(key=filter.Set[Key](in_=keys))
    by_path = Where(path=filter.Set[str](in_=paths))
    if len(paths) == 0:
        return by_key if len(keys) > 0 else None
    if len(keys) == 0:
        return by_path
    return Where(or_=[by_key, by_path])


def lookup_request(channels: Params) -> RetrieveRequest:
    """Returns the strict request that looks up each key and path of channels in the
    Core, in order. The Core returns one channel for each lookup, a repeat included.
    """
    where = Where(or_=[_lookup_where(r) for r in lookups(channels)])
    return RetrieveRequest(where=where, strict=True)


class Retriever:
    """Retrieves channel payloads from the Core."""

    _client: UnaryClient
    instrumentation: Instrumentation

    def __init__(
        self,
        *,
        client: UnaryClient,
        instrumentation: Instrumentation = NOOP,
    ) -> None:
        self._client = client
        self.instrumentation = instrumentation

    @trace("debug")
    def retrieve(self, channels: Params) -> list[Payload]:
        """Returns the channels at the keys and the paths of channels. A key or a path
        that no channel holds returns no channel.
        """
        where = list_where(channels)
        if where is None:
            return []
        return self.filter(RetrieveRequest(where=where))

    @trace("debug")
    def look_up(self, channels: Params) -> list[Payload]:
        """Looks up the channel of each key and path of channels, in order, a repeat
        included. Keys alone are read as retrieve reads them. Otherwise, the Core reads
        each string as a path: one with no '.' is the channel of that name at the top
        level, digits included.

        :raises NotFoundError: If a lookup finds no channel. For a path, the error names
            the paths of the channels of its name that the caller can see.
        :raises AccessDenied: If channels holds a path, and a lookup finds a channel
            that the caller cannot retrieve.
        """
        refs = lookups(channels)
        keys = [r for r in refs if not isinstance(r, str)]
        if len(keys) < len(refs):
            return self.filter(lookup_request(refs))
        by_key = {ch.key: ch for ch in self.retrieve(keys)}
        missing = [k for k in keys if k not in by_key]
        if len(missing) > 0:
            raise NotFoundError(f"channels not found matching {json.dumps(missing)}")
        return [by_key[k] for k in keys]

    @trace("debug")
    def look_up_found(self, channels: Params) -> dict[Lookup, Payload]:
        """Looks up each key and path of channels as look_up does, and returns the
        channel of each lookup that finds one, keyed by the lookup as given. A lookup
        that finds no channel is left out.
        """
        refs = lookups(channels)
        keys = [r for r in refs if not isinstance(r, str)]
        if len(keys) == len(refs):
            by_key = {ch.key: ch for ch in self.retrieve(keys)}
            return {k: by_key[k] for k in keys if k in by_key}
        try:
            return dict(zip(refs, self.look_up(refs), strict=True))
        except NotFoundError:
            found: dict[Lookup, Payload] = {}
            for ref in refs:
                try:
                    found[ref] = self.look_up(ref)[0]
                except NotFoundError:
                    continue
            return found

    @trace("debug")
    def top_level(self, names: list[str]) -> list[Payload]:
        """Returns the channels of names that are in no group. A name that finds no
        channel, or one that the caller cannot retrieve, returns no channel.
        """
        # The Core fails a request that names a channel that the caller cannot retrieve,
        # but inside an and it leaves the channel out.
        named = Where(name=filter.String(in_=names))
        return self.filter(
            RetrieveRequest(where=Where(and_=[named, Where(grouped=False)]))
        )

    @trace("debug")
    def filter(self, req: RetrieveRequest) -> list[Payload]:
        """Returns the channels req selects."""
        return self._client.send("/channel/retrieve", req, RetrieveResponse).channels
