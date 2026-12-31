// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, type resource, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { Task } from "@/feature/task";
import type { Notifications } from "@/platform/notifications";
import { checkInUse } from "@/platform/notifications/testutil";
import { createTaskStatus } from "@/platform/task/testutil";

const client = createTestClient();

// The Core creates only the task types it knows.
const SCANNER = OPCUA.Device.SCANNER;
const OTHER_SCAN_TYPE = "ethercat_scan";

const IN_PLACE_TYPE = "file_browser";

const RULE = Task.createNotificationRule([SCANNER], [IN_PLACE_TYPE]);

const createRack = async (): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("rack") });

const createServer = async (r: rack.Rack): Promise<void> => {
  await client.opcua.servers.create({
    rack: r.key,
    name: uniqueName("opc_server"),
    connection: { endpoint: "opc.tcp://localhost:4840" },
  });
};

const createTask = async (
  r: rack.Rack,
  { type = SCANNER.scanType, internal = true }: { type?: string; internal?: boolean },
): Promise<task.Task> =>
  await r.createTask({ name: uniqueName("task"), type, config: {}, internal });

describe("Task.createNotificationRule", () => {
  describe("kind", () => {
    it("should call a status that answers a command a reply", () => {
      expect(RULE.kind(createTaskStatus({ details: { cmd: "start-1" } }))).toBe(
        "reply",
      );
    });

    it("should call a status that answers no command a state", () => {
      expect(RULE.kind(createTaskStatus())).toBe("state");
    });
  });

  describe("inUse", () => {
    it("should hold a task that the user made in use", async () => {
      const tsk = await createTask(await createRack(), { internal: false });
      expect(await checkInUse(client, RULE, tsk.key)).toBe(true);
    });

    it("should hold a scanner in use with a server on its rack", async () => {
      const r = await createRack();
      const scanner = await createTask(r, {});
      await createServer(r);
      expect(await checkInUse(client, RULE, scanner.key)).toBe(true);
    });

    it("should not hold a scanner without a server on its rack in use", async () => {
      const r = await createRack();
      const scanner = await createTask(r, {});
      await createServer(await createRack());
      expect(await checkInUse(client, RULE, scanner.key)).toBe(false);
    });

    it("should hold an internal task of an unknown scan type in use", async () => {
      const tsk = await createTask(await createRack(), { type: OTHER_SCAN_TYPE });
      expect(await checkInUse(client, RULE, tsk.key)).toBe(true);
    });

    it("should hold a scanner on no rack in use", async () => {
      const scanner = await client.tasks.create({
        name: uniqueName("task"),
        type: SCANNER.scanType,
        config: {},
        internal: true,
      });
      expect(await checkInUse(client, RULE, scanner.key)).toBe(true);
    });

    it("should not hold a task that no longer exists in use", async () => {
      expect(await checkInUse(client, RULE, uuid.create())).toBe(false);
    });
  });

  const createIsShown =
    (shown: resource.ID[]): Notifications.IsShown =>
    async (id) =>
      shown.some((s) => s.type === id.type && s.key === id.key);

  describe("statesInPlace", () => {
    const checkStatesInPlace = async (
      key: string,
      shown: resource.ID[] = [],
    ): Promise<boolean | undefined> =>
      await RULE.statesInPlace?.({ client, key, isShown: createIsShown(shown) });

    it("should show the state of a shown task in place", async () => {
      const tsk = await createTask(await createRack(), { internal: false });
      expect(await checkStatesInPlace(tsk.key, [task.resourceID(tsk.key)])).toBe(true);
    });

    it("should not show the state of a task that is not shown in place", async () => {
      const tsk = await createTask(await createRack(), { internal: false });
      const other = await createTask(await createRack(), { internal: false });
      expect(await checkStatesInPlace(tsk.key, [task.resourceID(other.key)])).toBe(
        false,
      );
    });

    it("should not show the state of a task of an in-place type in place", async () => {
      const tsk = await createTask(await createRack(), { type: IN_PLACE_TYPE });
      expect(await checkStatesInPlace(tsk.key)).toBe(false);
    });
  });

  describe("repliesInPlace", () => {
    const checkRepliesInPlace = async (
      key: string,
      shown: resource.ID[] = [],
    ): Promise<boolean | undefined> =>
      await RULE.repliesInPlace?.({ client, key, isShown: createIsShown(shown) });

    it("should show the replies of a shown task in place", async () => {
      const tsk = await createTask(await createRack(), { internal: false });
      expect(await checkRepliesInPlace(tsk.key, [task.resourceID(tsk.key)])).toBe(true);
    });

    it("should show the replies of a task of an in-place type in place", async () => {
      const tsk = await createTask(await createRack(), { type: IN_PLACE_TYPE });
      expect(await checkRepliesInPlace(tsk.key)).toBe(true);
    });

    it("should show the replies of an in-place type when the check fails", async () => {
      const tsk = await createTask(await createRack(), { type: IN_PLACE_TYPE });
      const inPlace = await RULE.repliesInPlace?.({
        client,
        key: tsk.key,
        isShown: async () => {
          throw new Error("The Core is unreachable.");
        },
      });
      expect(inPlace).toBe(true);
    });

    it("should not show the replies of a task of another type in place", async () => {
      const tsk = await createTask(await createRack(), { internal: false });
      const other = await createTask(await createRack(), { internal: false });
      expect(await checkRepliesInPlace(tsk.key, [task.resourceID(other.key)])).toBe(
        false,
      );
    });

    it("should not show the replies of a missing task in place", async () => {
      expect(await checkRepliesInPlace(uuid.create())).toBe(false);
    });
  });
});
