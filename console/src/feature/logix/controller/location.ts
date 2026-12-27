// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { logix } from "@synnaxlabs/client";

import { Device } from "@/platform/device";

/** @returns the address of the controller. Its port is absent when it has none. */
export const formatLocation = ({
  address,
}: Pick<logix.controller.Controller, "address">): string =>
  Device.formatAddress(address.host, address.port);
