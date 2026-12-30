#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Literal

from pydantic import BaseModel

from x import patch


class DeleteRequest[K](BaseModel):
    """Asks the Core to delete the records with keys."""

    keys: list[K]


class ReplaceRequest[K](BaseModel):
    """Asks the Core to give the record with key the hardware of replacement."""

    key: K
    replacement: K


class DispatchRequest[K, A](BaseModel):
    """Asks the Core to apply actions, in order, to the record with key."""

    key: K
    dispatch_key: str = ""
    actions: list[A]


class SetAction(BaseModel):
    """Replaces the value at a path of a record."""

    type: Literal["set"] = "set"
    set: patch.Set
