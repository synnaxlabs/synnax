#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from collections.abc import Sequence
from typing import Literal
from urllib.parse import unquote

from freighter import UnaryClient
from synnax import channel
from synnax.opcua import server
from synnax.opcua.types_gen import ReadChannel, WriteChannel

_CORE_NAMESPACE = "http://opcfoundation.org/UA/"
_UNRESOLVED = re.compile(r"^ns=(?!0;)\d+;", re.IGNORECASE)


def _is_digits(s: str) -> bool:
    return s.isascii() and s.isdigit()


def _normalize_identifier(body: str) -> str:
    if len(body) < 3 or body[1] != "=":
        return body
    kind, identifier = body[0].lower(), body[2:]
    if kind == "i" and _is_digits(identifier):
        return f"i={int(identifier)}"
    if kind == "g":
        return f"g={identifier.lower()}"
    return f"{kind}={identifier}"


# The form that the Core stores a node ID in: no namespace for namespace 0, nsu=<uri>
# for a namespace URI, and ns=<index> only while the binding is unresolved.
def _normalize_node(node: str) -> str:
    cut = node.find(";")
    prefix = "" if cut == -1 else node[:cut].lower()
    body = _normalize_identifier(node[cut + 1 :])
    if prefix.startswith("nsu="):
        uri = unquote(node[4:cut])
        if uri == _CORE_NAMESPACE:
            return body
        return f"nsu={uri.replace('%', '%25').replace(';', '%3B')};{body}"
    if prefix.startswith("ns=") and _is_digits(prefix[3:]):
        index = int(prefix[3:])
        return body if index == 0 else f"ns={index};{body}"
    return _normalize_identifier(node)


def _same_node(stored: str, node: str) -> bool:
    stored, node = _normalize_node(stored), _normalize_node(node)
    if stored == node:
        return True
    # The scan task resolves ns=<index> to nsu=<uri> and keeps the identifier.
    return (
        _UNRESOLVED.match(node) is not None
        and stored.startswith("nsu=")
        and stored.split(";", 1)[1] == node.split(";", 1)[1]
    )


def _bind(
    stored: list[server.Read | server.Write],
    binding: server.Read | server.Write,
    kind: Literal["read", "write"],
) -> list[server.Action]:
    """Returns the actions that bind binding, and applies them to stored."""
    resolved = f"{kind}s"
    field = binding.field if isinstance(binding, server.Read) else ""
    node = _normalize_node(binding.node)
    same = [
        b
        for b in stored
        if b.channel == binding.channel
        or (
            (b.field if isinstance(b, server.Read) else "") == field
            and _normalize_node(b.node) == node
        )
    ]
    if any(
        b.channel == binding.channel and _same_node(b.node, binding.node) for b in same
    ):
        return []
    actions = [
        server.remove(server.RemovePayload(path=[list_], key=b.key))
        for b in same
        for list_ in (resolved, "unresolved")
    ]
    stored[:] = [b for b in stored if all(b is not s for s in same)] + [binding]
    value = binding.model_dump(mode="json")
    if _UNRESOLVED.match(binding.node) is None:
        path = resolved
    else:
        path = "unresolved"
        value["kind"] = kind
    return [*actions, server.insert(server.InsertPayload(path=[path], value=value))]


def write(
    client: UnaryClient,
    key: server.Key,
    reads: Sequence[ReadChannel] = (),
    writes: Sequence[WriteChannel] = (),
) -> None:
    """Binds the channels of a task to their nodes on the server. A binding replaces
    the binding of the same channel and the binding of the same node.

    :raises NotFoundError: If the server or a read channel does not exist.
    """
    servers = server.Client(client=client)
    srv = servers.retrieve(key=key)
    stored_reads: list[server.Read | server.Write] = [*srv.reads]
    stored_writes: list[server.Read | server.Write] = [*srv.writes]
    for u in srv.unresolved:
        (stored_reads if u.kind == "read" else stored_writes).append(u)
    reads = [r for r in reads if r.node_id and r.channel != 0]
    retriever = channel.Retriever(client=client)
    payloads = channel.retrieve_required(retriever, [r.channel for r in reads])
    indexes = {ch.key: ch.key if ch.is_index else ch.index for ch in payloads}
    actions: list[server.Action] = []
    for r in reads:
        read = server.Read(
            key=str(r.channel),
            node=r.node_id,
            field=r.field,
            index=indexes[r.channel],
            channel=r.channel,
        )
        actions += _bind(stored_reads, read, "read")
    for w in writes:
        if not w.node_id or w.cmd_channel == 0:
            continue
        write = server.Write(
            key=str(w.cmd_channel), node=w.node_id, channel=w.cmd_channel
        )
        actions += _bind(stored_writes, write, "write")
    servers.dispatch(key, actions)
