// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connectScript, GAS_ANALYZER, INTEGRATIONS } from "./common/bus";

export const driver = true;
export const integrations = INTEGRATIONS;

/**
 * Docs `reference/hardware/tcp/connect-server` (Connect a TCP device): connect the gas
 * analyzer at 192.168.1.20 on port 4001 from the devices toolbar. The Console saves the
 * device without connecting to it.
 */
export default connectScript(GAS_ANALYZER);
