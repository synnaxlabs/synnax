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

from synnax.channel.types_gen import UnitKey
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
    """Changes the name of the channel. A handle that the old name gives follows."""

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


class SetUnitPayload(BaseModel):
    """Gives the new samples of a channel a unit, or none for empty text. The samples
    that it has keep theirs. To correct a wrong unit, use :class:`LabelUnitPayload`.
    """

    unit: str


class SetUnitAction(BaseModel):
    type: Literal["set_unit"] = "set_unit"
    set_unit: SetUnitPayload


class LabelUnitPayload(BaseModel):
    """Corrects the text of a unit of the channel. No sample changes. Empty text means
    no unit.

    ``key`` is a key of ``Channel.units``. Key 0 is for the samples from before the
    channel had a unit.
    """

    key: UnitKey
    unit: str


class LabelUnitAction(BaseModel):
    type: Literal["label_unit"] = "label_unit"
    label_unit: LabelUnitPayload


# Action is an edit of a channel, in the form the Core takes. The Core emits the create
# action itself, so clients cannot send it.
Action = Annotated[
    SetAction
    | RemoveAction
    | InsertAction
    | MoveAction
    | RenameAction
    | SetUnitAction
    | LabelUnitAction,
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


def set_unit(payload: SetUnitPayload) -> SetUnitAction:
    return SetUnitAction(set_unit=payload)


def label_unit(payload: LabelUnitPayload) -> LabelUnitAction:
    return LabelUnitAction(label_unit=payload)
