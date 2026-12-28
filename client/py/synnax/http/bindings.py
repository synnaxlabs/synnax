#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from collections.abc import Iterable, Sequence
from urllib.parse import quote

from freighter import UnaryClient
from synnax import icd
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


_TEMPLATE = re.compile(r"\{([^}]*)\}")

# The bytes other than letters and digits that one path segment holds as they are, as
# the Driver encodes a path parameter.
_SEGMENT_MARKS = "-._~!$&'()*+,;=:@"


def _sent(
    msg: icd.Message, bindings: Sequence[icd.WriteBinding]
) -> tuple[http.Method, str, list[http.QueryParam]] | None:
    """Returns the method, path, and query parameters that msg sends with bindings, or
    None when msg is not an HTTP request. A parameter takes the string value that a
    binding gives it, else its default. A path parameter fills each {name} that names
    it as one path segment, encoded as the Driver encodes it, and a parameter with no
    value is left out."""
    if msg.http is None:
        return None
    given = {
        b.field: b.value.value
        for b in bindings
        if isinstance(b, icd.ValueWriteBinding)
        and isinstance(b.value, icd.StringWriteValue)
    }
    values: dict[tuple[icd.HTTPParameterLocation, str], str] = {}
    for p in msg.http.parameters:
        value = given.get(p.key, p.default)
        if value is not None:
            values[(p.location, p.name)] = value

    def fill(m: re.Match[str]) -> str:
        value = values.get(("path", m.group(1)))
        if value is None:
            return m.group(0)
        return quote(value, safe=_SEGMENT_MARKS)

    path = _TEMPLATE.sub(fill, msg.http.path)
    query = [
        http.QueryParam(parameter=name, value=value)
        for (location, name), value in values.items()
        if location == "query"
    ]
    return msg.http.method, path, query


def _messages(
    client: UnaryClient, keys: Iterable[icd.Key | None]
) -> dict[tuple[icd.Key, icd.MessageKey], icd.Message]:
    """Returns each message of the ICDs with keys, by ICD and message key."""
    unique = list({k for k in keys if k is not None})
    if not unique:
        return {}
    req = RetrieveRequest(where=icd.Where(key=filter.Set[icd.Key](in_=unique)))
    res = client.send("/icd/retrieve", req, RetrieveResponse)
    return {(ic.key, m.key): m for ic in res.icds for m in ic.messages}


def _pointer(msg: icd.Message, field: icd.FieldKey) -> str | None:
    if not isinstance(msg.payload, icd.JSONPayload):
        return None
    return next((f.pointer for f in msg.payload.fields if f.key == field), None)


def _reads(client: UnaryClient, endpoints: Sequence[ReadEndpoint]) -> list[server.Read]:
    endpoints = [ep for ep in endpoints if not ep.disabled]
    messages = _messages(client, (ep.icd for ep in endpoints))
    out: list[server.Read] = []
    for ep in endpoints:
        if ep.icd is None or ep.request is None:
            continue
        request = messages.get((ep.icd, ep.request.message))
        sent = None if request is None else _sent(request, ep.request.bindings)
        if sent is None:
            continue
        method, path, query = sent
        for m in ep.messages:
            reply = messages.get((ep.icd, m.message))
            for b in m.bindings:
                pointer = None if reply is None else _pointer(reply, b.field)
                if pointer is None or b.channel == 0:
                    continue
                out.append(
                    server.Read(
                        key=str(b.channel),
                        request=server.ReadRequest(
                            method=method, path=path, query=query
                        ),
                        pointer=pointer,
                        channel=b.channel,
                    )
                )
    return out


def _writes(
    client: UnaryClient, endpoints: Sequence[WriteEndpoint]
) -> list[server.Write]:
    endpoints = [ep for ep in endpoints if not ep.disabled]
    messages = _messages(client, (ep.icd for ep in endpoints))
    out: list[server.Write] = []
    for ep in endpoints:
        if ep.icd is None or ep.message is None:
            continue
        msg = messages.get((ep.icd, ep.message.message))
        sent = None if msg is None else _sent(msg, ep.message.bindings)
        if sent is None:
            continue
        method, path, query = sent
        out.extend(
            server.Write(
                key=str(b.channel),
                request=server.Request(method=method, path=path, query=query),
                channel=b.channel,
                field=b.field,
            )
            for b in ep.message.bindings
            if isinstance(b, icd.ChannelWriteBinding) and b.channel != 0
        )
    return out


def _identity(b: server.Read | server.Write) -> tuple[object, ...]:
    r = b.request
    if isinstance(b, server.Read):
        return _request(r.method, r.path, r.query), b.pointer
    return _request(r.method, r.path, r.query), b.field


def _value(b: server.Read | server.Write) -> tuple[object, ...]:
    if isinstance(b, server.Read):
        return _identity(b), b.channel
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

    :raises NotFoundError: If the server does not exist.
    """
    servers = server.Client(client=client)
    srv = servers.retrieve(key=key)
    actions: list[server.Action] = []
    stored: list[server.Read | server.Write] = list(srv.reads)
    for r in _reads(client, reads):
        acts, stored = _bind(stored, r, "reads")
        actions += acts
    stored = list(srv.writes)
    for w in _writes(client, writes):
        acts, stored = _bind(stored, w, "writes")
        actions += acts
    if actions:
        servers.dispatch(key, actions)
