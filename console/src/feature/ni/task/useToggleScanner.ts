// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, type rack } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { SCAN_TYPE } from "@/feature/ni/task/types";
import { Device } from "@/platform/device";

/**
 * Turns the NI device scanner of a rack off or on, and reports it once the Driver scans
 * that way.
 */
export const useToggleScanner = (rackKey: rack.Key) => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return () =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      // A retrieve with schemas skips the cache, and a dispatch needs the cached task.
      const scanner = await client.tasks.retrieve({
        type: SCAN_TYPE,
        rack: rackKey,
        one: true,
        includeStatus: true,
      });
      const r = await client.racks.retrieve({ key: rackKey, includeStatus: true });
      const disabled = !Device.isScanDisabled(r, scanner);
      const warning = await Device.setScanDisabled(client, r, scanner.key, disabled);
      addStatus(
        warning ?? {
          variant: "success",
          message: `${disabled ? "Disabled" : "Enabled"} NI device scanning`,
        },
      );
    }, "Failed to toggle NI device scanner");
};
