#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from freighter import UnaryClient
from synnax import group, resource
from synnax.channel import types_gen as channel
from synnax.exceptions import ValidationError
from synnax.impact.types_gen import (
    ApplyRequest,
    Change,
    DeleteChange,
    DeleteGroupsChange,
    DeleteGroupsResponse,
    DeleteResponse,
    Effect,
    ImportChange,
    ImportResponse,
    MoveChannelsChange,
    MoveChannelsResponse,
    MoveGroupsChange,
    MoveGroupsResponse,
    Plan,
    PlanRequest,
    RenameChannelChange,
    RenameChannelResponse,
    RenameGroupChange,
    RenameGroupResponse,
    UngroupGroupsChange,
    UngroupGroupsResponse,
)


class Pick(BaseModel):
    """A pick for the record of an entry of a plan.

    Attributes:
        record: Is the record of the entry.
        effect: Is the pick for the record.
    """

    record: resource.ID
    effect: Effect


def _wire_picks(picks: list[Pick] | None) -> dict[str, Effect]:
    by_record: dict[str, Effect] = {}
    for pick in picks or []:
        key = str(pick.record)
        if key in by_record:
            raise ValidationError(f"two picks for the record {key}")
        by_record[key] = pick.effect
    return by_record


def delete_channels(keys: list[channel.Key]) -> DeleteChange:
    """Returns the change that deletes the channels with keys."""
    return DeleteChange(records=[channel.resource_id(key) for key in keys])


def delete_groups(keys: list[group.Key]) -> DeleteGroupsChange:
    """Returns the change that deletes the channel folders with keys and their
    tombstones.
    """
    return DeleteGroupsChange(groups=keys)


def ungroup_groups(keys: list[group.Key]) -> UngroupGroupsChange:
    """Returns the change that moves the channels, folders, and tombstones in the
    channel folders with keys to their parents, then deletes the folders.
    """
    return UngroupGroupsChange(groups=keys)


def move_channels(
    keys: list[channel.Key], to: group.Key | None = None
) -> MoveChannelsChange:
    """Returns the change that moves the channels with keys to the channel folder to, or
    out of any folder for None, and heals each tombstone at a new path.
    """
    return MoveChannelsChange(channels=keys, group=to)


def rename_channel(key: channel.Key, name: str) -> RenameChannelChange:
    """Returns the change that renames the channel with key to name, and heals the
    tombstone at its new path.
    """
    return RenameChannelChange(channel=key, name=name)


def rename_group(key: group.Key, name: str) -> RenameGroupChange:
    """Returns the change that renames the channel folder with key to name."""
    return RenameGroupChange(group=key, name=name)


def move_groups(
    keys: list[group.Key], parent: group.Key | None = None
) -> MoveGroupsChange:
    """Returns the change that moves the channel folders with keys into the channel
    folder parent, or to the top for None.
    """
    return MoveGroupsChange(groups=keys, parent=parent)


def import_file(
    file: str,
    filename: str,
    parent: resource.ID | None = None,
    group: group.Key | None = None,
) -> ImportChange:
    """Returns the change that imports the file whose text is file. Its plan holds one
    entry for each raw channel key in the file: the entry of a live channel keeps the
    link, or drops it when the file's type can drop a link, and shows the path of the
    channel; the entry of a key of no channel drops the link, or detaches it for a
    task.
    """
    return ImportChange(file=file, filename=filename, parent=parent, group=group)


def _response_type(
    change: Change,
) -> (
    type[DeleteResponse]
    | type[DeleteGroupsResponse]
    | type[UngroupGroupsResponse]
    | type[MoveChannelsResponse]
    | type[RenameChannelResponse]
    | type[RenameGroupResponse]
    | type[MoveGroupsResponse]
    | type[ImportResponse]
):
    """Returns the type of the response to change."""
    if isinstance(change, DeleteGroupsChange):
        return DeleteGroupsResponse
    if isinstance(change, UngroupGroupsChange):
        return UngroupGroupsResponse
    if isinstance(change, MoveChannelsChange):
        return MoveChannelsResponse
    if isinstance(change, RenameChannelChange):
        return RenameChannelResponse
    if isinstance(change, RenameGroupChange):
        return RenameGroupResponse
    if isinstance(change, MoveGroupsChange):
        return MoveGroupsResponse
    if isinstance(change, ImportChange):
        return ImportResponse
    return DeleteResponse


class Client:
    """Lists every record that a change to records touches, such as a delete, a move,
    or a rename, and carries the change out.
    """

    _client: UnaryClient

    def __init__(self, client: UnaryClient) -> None:
        self._client = client

    def plan(
        self,
        change: Change,
        *,
        picks: list[Pick] | None = None,
    ) -> Plan:
        """Returns the plan of every record that change touches with the picks, and the
        token that apply checks. A delete pick on a channel adds the records that hold
        it. Writes nothing. Raises ValidationError when two picks name one record, and
        AccessDenied, which names no record, when the plan holds a record that the
        caller cannot retrieve.
        """
        req = PlanRequest(change=change, picks=_wire_picks(picks))
        return self._client.send("/impact/plan", req, _response_type(change)).plan

    def apply(
        self,
        change: Change,
        *,
        token: str = "",
        picks: list[Pick] | None = None,
    ) -> Plan:
        """Carries out change with the picks and returns the plan of the entries that
        it applied. With a token, it raises PlanChangedError before any write when the
        plan is no longer the one that the token names. Raises ValidationError when two
        picks name one record, and AccessDenied, which names no record, with no write
        when the plan holds a record that the caller cannot retrieve.
        """
        req = ApplyRequest(change=change, token=token, picks=_wire_picks(picks))
        return self._client.send("/impact/apply", req, _response_type(change)).plan
