// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { onTestFinished } from "vitest";

import type Synnax from "@/client";
import { rack } from "@/rack";
import { resource } from "@/resource";
import { status } from "@/status";
import { waitForStreamLive } from "@/testutil/connection";

/** What the Driver of a rack reports with each heartbeat. */
export type RackReport = Pick<rack.Status, "variant" | "message" | "details"> &
  Partial<Pick<rack.Status, "description">>;

const RUNNING: RackReport = {
  variant: "success",
  message: "Driver is running",
  details: { running: true },
};

const HEARTBEAT_PERIOD = TimeSpan.seconds(1);

/**
 * Sends the report for the rack at the rate of a Driver until the returned stop runs.
 * Resolves once the change stream of the client delivers a status of the rack. Stop
 * ends the reports, waits for the one in flight, and rejects with the error of the
 * first report that failed.
 *
 * @param report - What the Driver reports. Defaults to a running Driver.
 */
export const startRackHeartbeat = async (
  client: Synnax,
  r: rack.Rack,
  report: RackReport = RUNNING,
): Promise<() => Promise<void>> => {
  const send = async (): Promise<void> => {
    await client.statuses.set(
      status.create<typeof rack.statusDetailsZ>({
        ...report,
        owner: rack.resourceID(r.key),
        name: r.name,
      }),
    );
  };
  // The Core gives a new rack an unknown status, and a command wait that sees it fails.
  // The stream delivers statuses in order, so the wait ends once that status or the
  // report after it arrives.
  await waitForStreamLive(client.connection);
  const owner = resource.idToString(rack.resourceID(r.key));
  const { promise: delivered, resolve } = Promise.withResolvers<void>();
  const stopWrites = client.statuses.onWrite((stat, { local }) => {
    if (!local && stat.owner != null && resource.idToString(stat.owner) === owner)
      resolve();
  });
  try {
    await send();
    await delivered;
  } finally {
    stopWrites();
  }
  let tick: Promise<void> | null = null;
  let failure: Error | null = null;
  const interval = setInterval(() => {
    if (tick != null) return;
    tick = send()
      .catch((error: unknown) => {
        failure ??=
          error instanceof Error ? error : new Error(String(error), { cause: error });
      })
      .finally(() => {
        tick = null;
      });
  }, HEARTBEAT_PERIOD.milliseconds);
  return async () => {
    clearInterval(interval);
    await tick;
    if (failure != null) throw failure;
  };
};

/**
 * Creates a rack on the live Core whose Driver reports as running with the integration
 * until the test ends. A failed report fails the test. Call it inside a test.
 */
export const createRunningRack = async (
  client: Synnax,
  ...integrations: rack.Integration[]
): Promise<rack.Rack> => {
  const r = await client.racks.create({ name: uniqueName("rack"), integrations });
  onTestFinished(await startRackHeartbeat(client, r));
  return r;
};
