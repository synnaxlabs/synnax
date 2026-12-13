// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connectScript } from "./common/bus";
import { ENGINE, INTEGRATIONS } from "./common/can";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/can/connect-bus` (Connect a CAN bus): connect the engine bus
 * on `can0` at the default 500000 bit/s through the "Connect CAN bus" command. On
 * Linux, CAN bus is the last entry of the connect dialog, below the frame. The Console
 * saves the bus without opening the interface. Records on Linux only: see
 * `INTEGRATIONS`.
 */
export default connectScript(ENGINE, { palette: true });
