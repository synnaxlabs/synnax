// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, Synnax } from "@synnaxlabs/client";

/**
 * The RTSP scanner for the task notification rule. A rack has a configured camera once
 * it holds one.
 */
export const SCANNER = {
  scanType: "rtsp_scan",
  hasConfiguredDevice: async (client: Synnax, rack: rack.Key): Promise<boolean> =>
    (await client.rtsp.cameras.retrieve({ where: { rack: { eq: rack } }, limit: 1 }))
      .length > 0,
};
