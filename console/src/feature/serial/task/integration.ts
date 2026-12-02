// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Device } from "@/feature/serial/device";
import { PREFIX, READ_SCHEMAS } from "@/feature/serial/task/types";
import { Bus } from "@/platform/bus";

export const { useCreateRead, ReadSelectable, INTEGRATION, COMMANDS } =
  Bus.createReadTask({
    prefix: PREFIX,
    name: "serial",
    icon: Device.NETWORK.icon,
    deviceMake: Device.MAKE,
    schemas: READ_SCHEMAS,
  });
