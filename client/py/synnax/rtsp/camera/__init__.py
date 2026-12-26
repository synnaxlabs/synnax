#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from synnax.rtsp.camera.actions_gen import (
    Action,
    CreatePayload,
    InsertPayload,
    MovePayload,
    RemovePayload,
    SetAction,
    SetPayload,
    create,
    insert,
    move,
    remove,
    set,
)
from synnax.rtsp.camera.client import DELETE_CHANNEL, SET_CHANNEL, Client
from synnax.rtsp.camera.types_gen import (
    TYPE_RESOURCE_ID,
    Auth,
    Camera,
    Cursor,
    Key,
    NoneAuth,
    Read,
    Status,
    StatusDetails,
    UsernameAuth,
    Where,
    WhereInput,
    resource_id,
)

__all__ = [
    "DELETE_CHANNEL",
    "SET_CHANNEL",
    "TYPE_RESOURCE_ID",
    "Action",
    "Auth",
    "Camera",
    "Client",
    "CreatePayload",
    "Cursor",
    "InsertPayload",
    "Key",
    "MovePayload",
    "NoneAuth",
    "Read",
    "RemovePayload",
    "SetAction",
    "SetPayload",
    "Status",
    "StatusDetails",
    "UsernameAuth",
    "Where",
    "WhereInput",
    "create",
    "insert",
    "move",
    "remove",
    "resource_id",
    "set",
]
