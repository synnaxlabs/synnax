#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from typing import Annotated, Literal

from pydantic import BaseModel, Field

from x import patch

# Replaces the value at a path. It creates the absent objects on the path, and does
# nothing when the path goes through a missing list entry.
SetPayload = patch.Set

# Removes an entry from a list or a field from an object.
RemovePayload = patch.Remove

# Adds an entry to a list. It does nothing when an entry with the same key exists.
InsertPayload = patch.Insert

# Moves an entry in a list. It does nothing when the entry is missing.
MovePayload = patch.Move


class RenamePayload(BaseModel):
    """Renames the channel."""

    name: str


class SetAction(BaseModel):
    type: Literal["set"] = "set"
    set: SetPayload


class RemoveAction(BaseModel):
    type: Literal["remove"] = "remove"
    remove: RemovePayload


class InsertAction(BaseModel):
    type: Literal["insert"] = "insert"
    insert: InsertPayload


class MoveAction(BaseModel):
    type: Literal["move"] = "move"
    move: MovePayload


class RenameAction(BaseModel):
    type: Literal["rename"] = "rename"
    rename: RenamePayload


# Action is an edit of a channel, in the form the Core takes. The Core emits the create
# action itself, so clients cannot send it.
Action = Annotated[
    SetAction | RemoveAction | InsertAction | MoveAction | RenameAction,
    Field(discriminator="type"),
]


def set(payload: SetPayload) -> SetAction:
    return SetAction(set=payload)


def remove(payload: RemovePayload) -> RemoveAction:
    return RemoveAction(remove=payload)


def insert(payload: InsertPayload) -> InsertAction:
    return InsertAction(insert=payload)


def move(payload: MovePayload) -> MoveAction:
    return MoveAction(move=payload)


def rename(payload: RenamePayload) -> RenameAction:
    return RenameAction(rename=payload)
