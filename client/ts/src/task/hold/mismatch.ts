// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { observe } from "@synnaxlabs/x";

import type { connection } from "@/connection";
import { version } from "@/connection/version";
import type { query } from "@/query";
import type { rack } from "@/rack";
import { status } from "@/status";

/**
 * Returns the error of a rack whose Driver is on another minor than the Core, or
 * undefined when the two work together or a version is not known. Such a Driver runs no
 * command.
 */
export type MismatchFinder = (key: rack.Key) => Promise<Error | undefined>;

interface MismatchFinderConfig {
  connection: connection.Handle;
  cache: Pick<query.Cache, "live">;
  /** Returns the table of racks. */
  racks: () => Pick<rack.Client["store"], "retrieve">;
}

/**
 * Creates a finder that reads the version of the Driver from the cache while the change
 * stream is live. It sends a request for a rack that the cache does not hold, to
 * confirm a mismatch, and on each call without a live change stream.
 */
export const createMismatchFinder = ({
  connection,
  cache,
  racks,
}: MismatchFinderConfig): MismatchFinder => {
  const isSettled = ({ details }: connection.Status): boolean => !details.checking;
  return async (key) => {
    // The Core can come back on another minor, and the check after a reconnect says so.
    const { details } = await observe.until(
      connection,
      () => connection.status,
      isSettled,
    );
    const core = details.nodeVersion;
    if (core == null) return undefined;
    const findIncompatible = async (refresh: boolean): Promise<string | undefined> => {
      const [held] = await racks().retrieve([key], { refresh });
      const driver = held?.version;
      if (driver == null || version.isCompatible(driver, core)) return undefined;
      return driver;
    };
    try {
      if (cache.live && (await findIncompatible(false)) == null) return undefined;
      // A Driver stores its version before it runs, but its status can arrive first.
      const driver = await findIncompatible(true);
      if (driver == null) return undefined;
      return status.toError({
        variant: "error",
        message: `Driver ${driver} cannot work with Core ${core}`,
        description:
          "Install the Driver release that matches the Core, then restart the Driver.",
      });
    } catch {
      // A caller that cannot read the rack does not know the version of its Driver.
      return undefined;
    }
  };
};
