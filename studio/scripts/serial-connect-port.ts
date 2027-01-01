// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connectScript, INTEGRATIONS, SCALE } from "./common/bus";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/serial/connect-port` (Connect a serial port): connect the
 * scale on a simulated port at 115200 baud from the devices toolbar.
 */
export default connectScript(SCALE);
