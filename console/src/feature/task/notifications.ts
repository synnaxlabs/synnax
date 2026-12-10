// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  NotFoundError,
  type rack,
  status,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { errors, primitive } from "@synnaxlabs/x";

import type { Device } from "@/platform/device";
import type { Notifications } from "@/platform/notifications";

/** The scan task type of an integration and how to find its configured devices. */
export interface Scanner {
  scanType: string;
  /** Resolves whether the rack has a configured device of the integration. */
  hasConfiguredDevice: (client: Synnax, rack: rack.Key) => Promise<boolean>;
}

/**
 * Creates a scanner for each integration that has a scan task and keeps its devices in
 * the generic device table.
 */
export const createScanners = (
  integrations: Pick<Device.Integration, "make" | "scanType">[],
): Scanner[] =>
  integrations.flatMap(({ make, scanType }) =>
    scanType == null
      ? []
      : [
          {
            scanType,
            hasConfiguredDevice: async (client, rack) =>
              (await client.devices.retrieve({ make, rack })).some(
                ({ configured }) => configured,
              ),
          },
        ],
  );

const commandDetailsZ = task.statusDetailsZ().pick({ cmd: true });

const retrieveTask = async ({
  client,
  key,
}: Notifications.InUseParams): Promise<task.Task | null> => {
  try {
    return await client.tasks.retrieve({ key });
  } catch (e) {
    if (NotFoundError.matches(e)) return null;
    throw errors.fromUnknown(e);
  }
};

const isTaskShown = async ({
  key,
  isShown,
}: Notifications.PlaceParams): Promise<boolean> => await isShown(task.resourceID(key));

/**
 * Creates the notification rule for task statuses. A status that answers a command is a
 * reply. A scanner, which is an internal task whose type one of the scanners names, is
 * in use when its rack has a configured device of the scanner. Every other task is
 * always in use. A reply, or a problem that starts, does not notify while a focused
 * window shows its task, since the task's footer shows it there.
 * @param scanners - The scanner of each integration.
 * @param inPlaceTypes - The types of the tasks whose replies show only where their
 * commands were sent.
 */
export const createNotificationRule = (
  scanners: Scanner[],
  inPlaceTypes: string[],
): Notifications.Rule => ({
  kind: (stat) =>
    primitive.isNonZero(commandDetailsZ.safeParse(status.detailsOf(stat)).data?.cmd)
      ? "reply"
      : "state",
  inUse: async (args) => {
    const tsk = await retrieveTask(args);
    if (tsk == null) return false;
    if (!tsk.internal) return true;
    const scanner = scanners.find(({ scanType }) => scanType === tsk.type);
    if (scanner == null) return true;
    return await scanner.hasConfiguredDevice(args.client, tsk.rack);
  },
  statesInPlace: isTaskShown,
  repliesInPlace: async (args) => {
    const tsk = await retrieveTask(args);
    if (tsk != null && inPlaceTypes.includes(tsk.type)) return true;
    return await isTaskShown(args);
  },
  warningsDelayed: true,
});
