// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DEVICE } from "@/feature/can/task/device";
import { READ_SCHEMAS } from "@/feature/can/task/types";
import { Bus } from "@/platform/bus";

// A CAN device sends frames on its own, and the Core refuses a poll or a start request.
export const Read = Bus.createRead({
  device: DEVICE,
  schemas: READ_SCHEMAS,
  requestsUnsupported: true,
  identifier: "can",
});
