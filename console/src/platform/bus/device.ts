// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FC } from "react";

import type { Device } from "@/platform/device";

/** The device module of a make whose tasks run on one device. */
export interface DeviceModule<
  D extends { key: string; name: string; configured: boolean },
> {
  use: Device.WrapTaskFormParams<D>["use"];
  resourceID: Device.WrapTaskFormParams<D>["resourceID"];
  useConnectModal: Device.WrapTaskFormParams<D>["useConfigure"];
  useNoneSelected: () => Device.NoneSelectedParams;
  Select: FC;
}
