// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";

import { DEVICE } from "@/feature/can/task/device";
import { Requests } from "@/feature/can/task/Requests";
import { READ_SCHEMAS } from "@/feature/can/task/types";
import { Bus } from "@/platform/bus";

export const Read = Bus.createRead({
  device: DEVICE,
  schemas: READ_SCHEMAS,
  requests: { schema: can.readEntryZ, Fields: Requests },
  identifier: "can",
});
