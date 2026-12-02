// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Device } from "@/feature/serial/device";
import { READ_SCHEMAS } from "@/feature/serial/task/types";
import { Bus } from "@/platform/bus";

export const Read = Bus.createRead({
  device: {
    SCHEMAS: Device.SCHEMAS,
    use: Device.use,
    useConnectModal: Device.useConnectModal,
    useNoneSelected: Device.useNoneSelected,
    Select: Device.Select,
  },
  schemas: READ_SCHEMAS,
});
