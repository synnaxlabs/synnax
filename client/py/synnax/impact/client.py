#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
from typing import Literal

from pydantic import BaseModel

from freighter import FileTransport, HTTPStatusError, UnaryClient
from synnax import group as group_, resource
from synnax.channel import types_gen as channel
from synnax.exceptions import TooLargeError, ValidationError
from synnax.impact.types_gen import (
    ApplyRequest,
    Change,
    DeleteChange,
    DeleteGroupsChange,
    DeleteGroupsResponse,
    DeleteResponse,
    Effect,
    ImportApplyParams,
    ImportPlanParams,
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
from x.fs import FilePath


class Pick(BaseModel):
    """A pick for the record of an entry of a plan.

    Attributes:
        record: Is the record of the entry.
        effect: Is the pick for the record.
    """

    record: resource.ID
    effect: Effect


MAX_IMPORT_PICKS = 2_000
"""The most picks that the plan or apply of an import takes. The picks of an import go
in the URL of its upload, and the Core takes at most 100 kB of request headers."""

MAX_IMPORT_SIZE = 4 << 20
"""The largest file in bytes that the plan or apply of an import sends. The file is the
whole body of the request, and the Core takes the body that RequestSizeLimit of
Freighter's HTTP router (freighter/go/http/router.go) allows: 4 MiB by default."""

_PAYLOAD_TOO_LARGE = 413


class ImportChange(BaseModel):
    """The change that imports a file. Its plan and apply upload the file as the body of
    the request, so the Core takes every file that client.imex.import_ takes.

    Attributes:
        file: Is the path of the file, which the client reads for each request.
        filename: Is the name of the file, which names the imported record when the
            file holds no name.
        parent: Is the record to create the imported record under.
        group: Is the group to put the imported record in.
    """

    type: Literal["import"] = "import"
    file: FilePath
    filename: str
    parent: resource.ID | None = None
    group: group_.Key | None = None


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


def delete_groups(keys: list[group_.Key]) -> DeleteGroupsChange:
    """Returns the change that deletes the channel folders with keys and their
    tombstones.
    """
    return DeleteGroupsChange(groups=keys)


def ungroup_groups(keys: list[group_.Key]) -> UngroupGroupsChange:
    """Returns the change that moves the channels, folders, and tombstones in the
    channel folders with keys to their parents, then deletes the folders.
    """
    return UngroupGroupsChange(groups=keys)


def move_channels(
    keys: list[channel.Key], to: group_.Key | None = None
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


def rename_group(key: group_.Key, name: str) -> RenameGroupChange:
    """Returns the change that renames the channel folder with key to name."""
    return RenameGroupChange(group=key, name=name)


def move_groups(
    keys: list[group_.Key], parent: group_.Key | None = None
) -> MoveGroupsChange:
    """Returns the change that moves the channel folders with keys into the channel
    folder parent, or to the top for None.
    """
    return MoveGroupsChange(groups=keys, parent=parent)


def import_file(
    file: FilePath,
    filename: str | None = None,
    parent: resource.ID | None = None,
    group: group_.Key | None = None,
) -> ImportChange:
    """Returns the change that imports the file at the path file, named filename, or
    the base name of file for None. Its plan holds one entry for each raw channel key in
    the file: the entry of a live channel keeps the link, or drops it when the file's
    type can drop a link, and shows the path of the channel; the entry of a key of no
    channel drops the link, or detaches it for a task.
    """
    if filename is None:
        filename = os.path.basename(os.fspath(file))
    return ImportChange(file=file, filename=filename, parent=parent, group=group)


def _import_picks(picks: list[Pick] | None) -> dict[str, Effect]:
    if picks is not None and len(picks) > MAX_IMPORT_PICKS:
        raise ValidationError(
            f"an import takes at most {MAX_IMPORT_PICKS:,} picks, "
            f"and this one has {len(picks):,}"
        )
    return _wire_picks(picks)


def _too_large(size: int) -> str:
    return (
        f"the file has {size:,} bytes, and an import takes at most {MAX_IMPORT_SIZE:,}"
    )


type _Response = (
    DeleteResponse
    | DeleteGroupsResponse
    | UngroupGroupsResponse
    | MoveChannelsResponse
    | RenameChannelResponse
    | RenameGroupResponse
    | MoveGroupsResponse
)


def _response_type(change: Change) -> type[_Response]:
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
    return DeleteResponse


class Client:
    """Lists every record that a change to records touches, such as a delete, a move,
    or a rename, and carries the change out.
    """

    _client: UnaryClient
    _file_transport: FileTransport

    def __init__(self, client: UnaryClient, file_transport: FileTransport) -> None:
        self._client = client
        self._file_transport = file_transport

    def plan(
        self,
        change: Change | ImportChange,
        *,
        picks: list[Pick] | None = None,
    ) -> Plan:
        """Returns the plan of every record that change touches with the picks, and the
        token that apply checks. A delete pick on a channel adds the records that hold
        it. Writes nothing. Raises ValidationError when two picks name one record, or
        an import has more than MAX_IMPORT_PICKS picks, TooLargeError when the file of
        an import is larger than MAX_IMPORT_SIZE or the Core takes no request this
        large, and AccessDenied, which names no record, when the plan holds a record
        that the caller cannot retrieve.
        """
        if isinstance(change, ImportChange):
            params = ImportPlanParams(
                filename=change.filename,
                parent=change.parent,
                group=change.group,
                picks=_import_picks(picks),
            )
            return self._upload("/impact/import/plan", change.file, params)
        req = PlanRequest(change=change, picks=_wire_picks(picks))
        return self._send("/impact/plan", req, _response_type(change))

    def apply(
        self,
        change: Change | ImportChange,
        *,
        token: str = "",
        picks: list[Pick] | None = None,
    ) -> Plan:
        """Carries out change with the picks and returns the plan of the entries that
        it applied. With a token, it raises PlanChangedError before any write when the
        plan is no longer the one that the token names. Raises ValidationError when two
        picks name one record, or an import has more than MAX_IMPORT_PICKS picks,
        TooLargeError when the file of an import is larger than MAX_IMPORT_SIZE or the
        Core takes no request this large, and AccessDenied, which names no record, with
        no write when the plan holds a record that the caller cannot retrieve.
        """
        if isinstance(change, ImportChange):
            params = ImportApplyParams(
                filename=change.filename,
                parent=change.parent,
                group=change.group,
                picks=_import_picks(picks),
                token=token,
            )
            return self._upload("/impact/import/apply", change.file, params)
        req = ApplyRequest(change=change, token=token, picks=_wire_picks(picks))
        return self._send("/impact/apply", req, _response_type(change))

    def _send(
        self,
        target: str,
        req: PlanRequest | ApplyRequest,
        res_t: type[_Response],
    ) -> Plan:
        """Sends req to target and returns the plan of the response."""
        try:
            return self._client.send(target, req, res_t).plan
        except HTTPStatusError as e:
            if e.status != _PAYLOAD_TOO_LARGE:
                raise
            raise TooLargeError(
                "the change is larger than the Core takes in one request"
            ) from e

    def _upload(self, target: str, file: FilePath, params: ImportPlanParams) -> Plan:
        """Uploads file to target with params and returns the plan of the response. It
        sends no file larger than MAX_IMPORT_SIZE.
        """
        size = os.path.getsize(file)
        if size > MAX_IMPORT_SIZE:
            raise TooLargeError(_too_large(size))
        try:
            return self._file_transport.upload(
                target,
                file,
                ImportResponse,
                params=params.model_dump(mode="json", exclude_none=True),
            ).plan
        except HTTPStatusError as e:
            if e.status != _PAYLOAD_TOO_LARGE:
                raise
            raise TooLargeError(_too_large(size)) from e
