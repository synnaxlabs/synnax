#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence

from freighter import UnaryClient
from synnax import channel, icd
from synnax.http import server
from synnax.http.types_gen import ReadEndpoint, WriteEndpoint
from synnax.icd.types_gen import RetrieveRequest, RetrieveResponse
from x import filter, http


def _request(
    method: http.Method, path: str, query: Sequence[http.QueryParam]
) -> tuple[str, str, list[tuple[str, str]]]:
    """Returns the form that the Core stores a request in."""
    path = "" if path == "" else "/" + path.lstrip("/")
    return method, path, sorted((q.parameter, q.value) for q in query)


def _pointers(
    client: UnaryClient, endpoints: Sequence[ReadEndpoint]
) -> dict[tuple[icd.Key, icd.MessageKey, icd.FieldKey], str]:
    keys = list({ep.icd for ep in endpoints if ep.icd is not None})
    if not keys:
        return {}
    req = RetrieveRequest(where=icd.Where(key=filter.Set[icd.Key](in_=keys)))
    res = client.send("/icd/retrieve", req, RetrieveResponse)
    return {
        (ic.key, m.key, f.key): f.pointer
        for ic in res.icds
        for m in ic.messages
        if isinstance(m.payload, icd.JSONPayload)
        for f in m.payload.fields
    }


def _reads(client: UnaryClient, endpoints: Sequence[ReadEndpoint]) -> list[server.Read]:
    endpoints = [ep for ep in endpoints if not ep.disabled]
    pointers = _pointers(client, endpoints)
    bound: list[tuple[ReadEndpoint, str, channel.Key]] = []
    for ep in endpoints:
        for m in ep.messages:
            for b in m.bindings:
                if ep.icd is None or b.channel == 0:
                    continue
                pointer = pointers.get((ep.icd, m.message, b.field))
                if pointer is not None:
                    bound.append((ep, pointer, b.channel))
    retriever = channel.Retriever(client=client)
    payloads = retriever.look_up([ch for _, _, ch in bound])
    indexes = {ch.key: ch.key if ch.is_index else ch.index for ch in payloads}
    return [
        server.Read(
            key=str(ch),
            request=server.ReadRequest(
                method=ep.method, path=ep.path, query=ep.query_params
            ),
            pointer=pointer,
            index=indexes[ch],
            channel=ch,
        )
        for ep, pointer, ch in bound
        if indexes.get(ch, 0) != 0
    ]


def _writes(endpoints: Sequence[WriteEndpoint]) -> list[server.Write]:
    return [
        server.Write(
            key=str(b.channel),
            request=server.Request(
                method=ep.method, path=ep.path, query=ep.query_params
            ),
            channel=b.channel,
            field=b.field,
        )
        for ep in endpoints
        if not ep.disabled and ep.message is not None
        for b in ep.message.bindings
        if isinstance(b, icd.ChannelWriteBinding) and b.channel != 0
    ]


def _identity(b: server.Read | server.Write) -> tuple[object, ...]:
    r = b.request
    if isinstance(b, server.Read):
        return _request(r.method, r.path, r.query), b.pointer
    return _request(r.method, r.path, r.query), b.field


def _value(b: server.Read | server.Write) -> tuple[object, ...]:
    if isinstance(b, server.Read):
        return _identity(b), b.channel, b.index
    return _identity(b), b.channel, b.field


def _bind(
    stored: Sequence[server.Read | server.Write],
    binding: server.Read | server.Write,
    path: str,
) -> tuple[list[server.Action], list[server.Read | server.Write]]:
    """Returns the actions that bind binding, and stored once they apply."""
    identity = _identity(binding)
    same = [
        b for b in stored if b.channel == binding.channel or _identity(b) == identity
    ]
    if any(_value(b) == _value(binding) for b in same):
        return [], list(stored)
    # The key goes too, as a binding that another write stored after stored was read
    # can hold it.
    keys = dict.fromkeys([*(b.key for b in same), binding.key])
    actions: list[server.Action] = [
        *(server.remove(server.RemovePayload(path=[path], key=k)) for k in keys),
        server.insert(
            server.InsertPayload(path=[path], value=binding.model_dump(mode="json"))
        ),
    ]
    return actions, [*(b for b in stored if all(b is not s for s in same)), binding]


def write(
    client: UnaryClient,
    key: server.Key,
    reads: Sequence[ReadEndpoint] = (),
    writes: Sequence[WriteEndpoint] = (),
) -> None:
    """Binds the channels of the endpoints of a task to the server. A binding replaces
    the binding of the same channel. A read binding also replaces the read binding of
    the same request and pointer, and a write binding the write binding of the same
    request and field.

    :raises NotFoundError: If the server or a read channel does not exist.
    """
    servers = server.Client(client=client)
    srv = servers.retrieve(key=key)
    actions: list[server.Action] = []
    stored: list[server.Read | server.Write] = list(srv.reads)
    for r in _reads(client, reads):
        acts, stored = _bind(stored, r, "reads")
        actions += acts
    stored = list(srv.writes)
    for w in _writes(writes):
        acts, stored = _bind(stored, w, "writes")
        actions += acts
    if actions:
        servers.dispatch(key, actions)
