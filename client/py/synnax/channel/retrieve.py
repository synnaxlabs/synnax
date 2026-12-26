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
from collections import Counter
from unicodedata import normalize

from alamos import NOOP, Instrumentation, trace
from freighter import UnaryClient
from synnax import project as project_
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


def lookup_request(channels: Params, project: project_.Key | None) -> RetrieveRequest:
    """Returns the strict request that looks up each key and path of channels in the
    Core, in order. The Core returns one channel for each lookup, a repeat included. It
    reads each path in project, or in every project when project is None.
    """
    where = Where(or_=[_lookup_where(r) for r in lookups(channels)])
    return RetrieveRequest(where=where, strict=True, project=project)


class Retriever:
    """Retrieves channel payloads from the Core. It reads each path in one project, or
    in every project when it has none.
    """

    _client: UnaryClient
    # The key of the project, once a lookup by its name found it.
    _project: project_.Lookup | None
    instrumentation: Instrumentation

    def __init__(
        self,
        *,
        client: UnaryClient,
        project: project_.Lookup | None = None,
        instrumentation: Instrumentation = NOOP,
    ) -> None:
        self._client = client
        self._project = project
        self.instrumentation = instrumentation

    def in_project(self, project: project_.Lookup | None) -> Retriever:
        """Returns a retriever that reads each path from the top of project and of the
        Core-wide part, or this one when project is None.
        """
        if project is None:
            return self
        return Retriever(
            client=self._client, project=project, instrumentation=self.instrumentation
        )

    def project_key(self) -> project_.Key | None:
        """Returns the key of the project, if any. The first call for a project given by
        its name asks the Core.

        :raises NotFoundError: If no project has the name.
        :raises MultipleFoundError: If several projects have the name.
        """
        if self._project is None:
            return None
        key = project_.look_up_key(self._client, self._project)
        self._project = key
        return key

    @trace("debug")
    def retrieve(self, channels: Params) -> list[Payload]:
        """Returns the channels at the keys and the paths of channels. A key or a path
        that no channel holds returns no channel.

        :raises MultipleFoundError: If several projects hold a channel at a path, and
            the retriever has no project.
        """
        where = list_where(channels)
        if where is None:
            return []
        if all(not isinstance(r, str) for r in lookups(channels)):
            return self.filter(RetrieveRequest(where=where))
        req = RetrieveRequest(where=where, project=self.project_key())
        return self.at_paths(channels, req)

    def at_paths(self, channels: Params, req: RetrieveRequest) -> list[Payload]:
        """Returns the channels that req selects by the keys and the paths of channels.

        :raises MultipleFoundError: If several projects hold a channel at one of the
            paths, and req has no project.
        """
        # In one project, a path finds at most one channel.
        if req.project is not None:
            return self.filter(req)
        found = self.filter(req.model_copy(update={"include_path": True}))
        held = Counter(ch.path for ch in found)
        for ref in lookups(channels):
            # The Core reads a path in NFC. Two keys can name channels at one path.
            if isinstance(ref, str) and held[normalize("NFC", ref)] > 1:
                # The Core writes the error, since it names the project of each channel.
                self.filter(lookup_request(ref, None))
        if req.include_path:
            return found
        return [ch.model_copy(update={"path": None}) for ch in found]

    @trace("debug")
    def look_up(self, channels: Params) -> list[Payload]:
        """Looks up the channel of each key and path of channels, in order, a repeat
        included. Keys alone are read as retrieve reads them. Otherwise, the Core reads
        each string as a path: one with no '.' is the channel of that name at the top
        level, digits included.

        :raises NotFoundError: If a lookup finds no channel. For a path, the error names
            the paths of the channels of its name that the caller can see.
        :raises MultipleFoundError: If several projects hold a channel at a path, and
            the retriever has no project.
        :raises AccessDenied: If channels holds a path, and a lookup finds a channel
            that the caller cannot retrieve.
        """
        refs = lookups(channels)
        keys = [r for r in refs if not isinstance(r, str)]
        if len(keys) < len(refs):
            return self.filter(lookup_request(refs, self.project_key()))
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

        :raises NotFoundError: If channels holds a path, and the project of the
            retriever does not exist.
        """
        refs = lookups(channels)
        keys = [r for r in refs if not isinstance(r, str)]
        if len(keys) == len(refs):
            by_key = {ch.key: ch for ch in self.retrieve(keys)}
            return {k: by_key[k] for k in keys if k in by_key}
        try:
            return dict(zip(refs, self.look_up(refs), strict=True))
        except NotFoundError:
            # A retrieve leaves out a missing channel, and fails for a missing project.
            return {ref: ch for ref in refs for ch in self.retrieve(ref)}

    @trace("debug")
    def top_level(self, names: list[str]) -> list[Payload]:
        """Returns the channels of names that are in no group. A name that finds no
        channel, or one that the caller cannot retrieve, returns no channel.
        """
        # A name with no '.' is the path of a channel in no group. The Core fails a
        # request that names a channel that the caller cannot retrieve, but inside an
        # and it leaves the channel out.
        at_top = Where(path=filter.Set[str](in_=names))
        return self.filter(
            RetrieveRequest(where=Where(and_=[at_top]), project=self.project_key())
        )

    @trace("debug")
    def filter(self, req: RetrieveRequest) -> list[Payload]:
        """Returns the channels req selects."""
        return self._client.send("/channel/retrieve", req, RetrieveResponse).channels
