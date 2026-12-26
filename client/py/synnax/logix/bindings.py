#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterable, Mapping, Sequence
from typing import get_args

from freighter import UnaryClient
from synnax import channel
from synnax.logix import controller
from synnax.logix.types_gen import ReadChannel, WriteChannel
from x import telem

_NUMERIC_DATA_TYPES: Mapping[str, telem.NumericDataType] = {
    data_type: data_type for data_type in get_args(telem.NumericDataType)
}


def _bind(
    path: str,
    binding: controller.Read | controller.Write,
    replaced: Iterable[channel.Key] = (),
) -> list[controller.Action]:
    """Returns the actions that put binding in the list at path, in place of the binding
    of its channel and of the replaced channels."""
    # The Core keys a binding by its channel, and a remove of a missing key does
    # nothing.
    keys = dict.fromkeys([binding.key, *(str(ch) for ch in replaced)])
    value = binding.model_dump(mode="json")
    # No entry has an empty key, so the binding goes last.
    insert = controller.InsertPayload(path=[path], value=value, after="")
    return [
        *(
            controller.remove(controller.RemovePayload(path=[path], key=key))
            for key in keys
        ),
        controller.insert(insert),
    ]


def write(
    client: UnaryClient,
    key: controller.Key,
    reads: Sequence[ReadChannel] = (),
    writes: Sequence[WriteChannel] = (),
) -> None:
    """Binds the channels of a task to their tags on the controller. A binding replaces
    the binding of the same channel. A write also replaces the write to the same tag,
    whatever the case of its name. The reads of other channels stay, as other tasks can
    read the same tag.

    :raises NotFoundError: If the controller does not exist.
    :raises ValidationError: If a channel does not exist, or another deploy bound the
        tag of a write at the same time.
    """
    controllers = controller.Client(client=client)
    stored = controllers.retrieve(key)
    actions: list[controller.Action] = []
    read_tags = {b.channel: b.tag for b in stored.reads}
    for r in reads:
        if not r.tag or r.channel == 0 or read_tags.get(r.channel) == r.tag:
            continue
        read_tags[r.channel] = r.tag
        actions += _bind(
            "reads", controller.Read(key=str(r.channel), tag=r.tag, channel=r.channel)
        )
    write_tags = {b.channel: b.tag for b in stored.writes}
    for w in writes:
        if not w.tag or w.cmd_channel == 0 or write_tags.get(w.cmd_channel) == w.tag:
            continue
        same = [ch for ch, tag in write_tags.items() if tag.lower() == w.tag.lower()]
        for ch in same:
            del write_tags[ch]
        write_tags[w.cmd_channel] = w.tag
        write = controller.Write(
            key=str(w.cmd_channel), tag=w.tag, channel=w.cmd_channel
        )
        actions += _bind("writes", write, same)
    if actions:
        controllers.dispatch(key, actions)


def fill_data_types(
    client: UnaryClient,
    reads: Sequence[ReadChannel] = (),
    writes: Sequence[WriteChannel] = (),
) -> None:
    """Gives each channel of a task the data type of its Synnax channel. The Console
    creates a new channel for a tag when the two differ. A channel that does not exist
    or that holds no numbers keeps its data type.
    """
    keyed = [*((r.channel, r) for r in reads), *((w.cmd_channel, w) for w in writes)]
    keys = [key for key, _ in keyed if key != 0]
    found = {ch.key: ch for ch in channel.Retriever(client=client).retrieve(keys)}
    for key, task_channel in keyed:
        if key not in found:
            continue
        data_type = _NUMERIC_DATA_TYPES.get(str(found[key].data_type))
        if data_type is not None:
            task_channel.data_type = data_type
