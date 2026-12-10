// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connectScript, FLOW_CONTROLLER, INTEGRATIONS } from "./common/bus";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/udp/connect-socket` (Connect a UDP device): connect the flow
 * controller on local port 5006 with the remote address 192.168.1.30:5005 from the
 * devices toolbar. The Console saves the device without opening the port.
 */
export default connectScript(FLOW_CONTROLLER);
