// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NETWORK } from "@/feature/serial/device/network";
import { useConnectModal } from "@/feature/serial/device/useConnectModal";
import { Device } from "@/platform/device";

export const { Select, useNoneSelected } = Device.createSelect({
  network: NETWORK,
  emptyContent: "No serial devices connected",
  useConnectModal,
});
