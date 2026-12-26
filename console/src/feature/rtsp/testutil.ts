// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, rtsp, Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

/** Creates a rack that reads cameras on the live Core. The Core allows no other. */
export const createRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("rtsp_rack"), integrations: ["rtsp"] });

/** Creates a camera on the rack on the live Core. */
export const createCamera = async (
  client: Synnax,
  rack: rack.Key,
  fields: Partial<rtsp.camera.New> = {},
): Promise<rtsp.camera.Camera> =>
  await client.rtsp.cameras.create({
    rack,
    name: uniqueName("camera"),
    address: { host: "127.0.0.1", port: 8554 },
    ...fields,
  });
