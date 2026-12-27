// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sleep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { NotFoundError, ValidationError } from "@/index";
import { logix } from "@/logix";
import { query } from "@/query";
import { resource } from "@/resource";
import {
  createTestClient,
  describeNameOrder,
  expectGroupMove,
  expectLive,
  expectProjectMove,
  subscribeSearch,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const ADDRESS = { host: "localhost" };

describe("Logix controller", async () => {
  await other.connect();
  const rack = await client.racks.create({
    name: "logix-controller-test",
    integrations: ["logix"],
  });
  const create = async (
    name = uniqueName("PLC"),
  ): Promise<logix.controller.Controller> =>
    await client.logix.controllers.create({
      rack: rack.key,
      name,
      address: ADDRESS,
    });
  const rename = (name: string): logix.controller.Action =>
    logix.controller.set({ path: ["name"], value: name });

  describe("create", () => {
    it("should store the controller with the default path", async () => {
      const c = await create();
      expect(c.path).toBe("1,0");
      const retrieved = await client.logix.controllers.retrieve({ key: c.key });
      expect(retrieved).toEqual(c);
    });

    it("should return the controller without a status", async () => {
      const c = await create();
      expect(c.status).toBeUndefined();
    });

    it("should create several controllers", async () => {
      const [a, b] = [uniqueName("A"), uniqueName("B")];
      const controllers = await client.logix.controllers.create([
        {
          rack: rack.key,
          name: a,
          address: ADDRESS,
        },
        {
          rack: rack.key,
          name: b,
          address: ADDRESS,
          path: "1,3",
        },
      ]);
      expect(controllers.map((c) => c.name)).toEqual([a, b]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const name = uniqueName("Right after");
      const key = uuid.create();
      const created = client.logix.controllers.create(
        {
          key,
          rack: rack.key,
          name: uniqueName("PLC"),
          address: ADDRESS,
        },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.logix.controllers.dispatch(key, rename(name));
      await created;
      await renamed;
      const retrieved = await client.logix.controllers.retrieve({ key });
      expect(retrieved.name).toBe(name);
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.logix.controllers.create({
          rack: 999_999,
          name: "Bad",
          address: ADDRESS,
        }),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a ValidationError for a key that another controller holds", async () => {
      const c = await create();
      await expect(
        client.logix.controllers.create({ ...c, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.logix.controllers.retrieve({ key: c.key });
      expect(retrieved.name).toBe(c.name);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic controller when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.logix.controllers.create(
          {
            key,
            rack: rack.key,
            name: uniqueName("Optimistic"),
            address: ADDRESS,
          },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.logix.controllers.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the controller when a delete fails", async () => {
      const c = await create();
      await expect(
        client.logix.controllers.delete(c.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.logix.controllers.watch(c.key).getCached()).name).toBe(
        c.name,
      );
    });
  });

  describe("retrieve", () => {
    it("should include the status of the controller", async () => {
      const c = await create();
      const retrieved = await client.logix.controllers.retrieve({
        key: c.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(logix.controller.resourceID(c.key));
      expect(retrieved.status?.details.controller).toBe(c.key);
    });

    it("should update the status of a cached controller", async () => {
      const c = await create();
      const params = { key: c.key, includeStatus: true };
      onTestFinished(client.logix.controllers.watch(params).onChange(() => {}));
      await client.logix.controllers.retrieve(params);
      await client.statuses.set({
        owner: logix.controller.resourceID(c.key),
        name: c.name,
        variant: "success",
        message: "Controller connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, controller: c.key, connected: true },
      });
      await expect
        .poll(() => {
          const cached = client.logix.controllers.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Controller connected");
    });

    it("should include the statuses of a filtered list", async () => {
      const c = await create();
      const controllers = await client.logix.controllers.retrieve({
        rack: rack.key,
        includeStatus: true,
      });
      const listed = controllers.find(({ key }) => key === c.key);
      expect(listed?.status?.owner).toEqual(logix.controller.resourceID(c.key));
    });

    it("should update the status of a controller in a watched list", async () => {
      const c = await create();
      const list = client.logix.controllers.watch({
        rack: rack.key,
        includeStatus: true,
      });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await client.statuses.set({
        owner: logix.controller.resourceID(c.key),
        name: c.name,
        variant: "warning",
        message: "Listed controller degraded",
        time: TimeStamp.now(),
        details: { rack: rack.key, controller: c.key, connected: false },
      });
      await expect
        .poll(
          () =>
            list.getCached()?.records.find(({ key }) => key === c.key)?.status?.message,
        )
        .toBe("Listed controller degraded");
    });

    it("should filter controllers by rack", async () => {
      const c = await create();
      const controllers = await client.logix.controllers.retrieve({ rack: rack.key });
      expect(controllers.map(({ key }) => key)).toContain(c.key);
    });

    it("should throw a NotFoundError for a missing controller", async () => {
      await expect(
        client.logix.controllers.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describeNameOrder(client, client.logix.controllers, {
    prefix: "logix",
    integrations: ["logix"],
    createNew: (rack, name): logix.controller.New => ({
      rack,
      name,
      address: ADDRESS,
    }),
  });

  describe("dispatch", () => {
    it("should keep edits to different fields from separate dispatches", async () => {
      const name = uniqueName("Renamed");
      const c = await create();
      await client.logix.controllers.dispatch(c.key, rename(name));
      await client.logix.controllers.dispatch(
        c.key,
        logix.controller.set({ path: ["path"], value: "1,3" }),
      );
      const retrieved = await client.logix.controllers.retrieve({ key: c.key });
      expect(retrieved.name).toBe(name);
      expect(retrieved.path).toBe("1,3");
    });

    it("should apply the actions to the cached controller before the Core replies", async () => {
      const name = uniqueName("Pending");
      const c = await create();
      await client.logix.controllers.retrieve({ key: c.key });
      const sent = client.logix.controllers.dispatch(c.key, rename(name));
      expect(expectLive(client.logix.controllers.watch(c.key).getCached()).name).toBe(
        name,
      );
      await sent;
    });

    it("should roll the cached controller back when the Core refuses", async () => {
      const c = await create();
      await client.logix.controllers.retrieve({ key: c.key });
      await expect(
        client.logix.controllers.dispatch(c.key, rename("")),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.logix.controllers.watch(c.key).getCached()).name).toBe(
        c.name,
      );
    });

    it("should refuse an action the cached controller cannot hold", async () => {
      const c = await create();
      await client.logix.controllers.retrieve({ key: c.key });
      await expect(
        client.logix.controllers.dispatch(
          c.key,
          logix.controller.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      expect((await client.logix.controllers.retrieve({ key: c.key })).key).toBe(c.key);
    });

    it("should throw a ValidationError for an invalid result", async () => {
      const c = await create();
      await expect(
        client.logix.controllers.dispatch(c.key, rename("")),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a NotFoundError for a missing controller", async () => {
      await expect(
        client.logix.controllers.dispatch(uuid.create(), rename("Missing")),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the controller", async () => {
      const c = await create();
      await client.logix.controllers.delete(c.key);
      await expect(client.logix.controllers.retrieve({ key: c.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a controller another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.logix.controllers.onSet((controller) =>
        seen.push(controller.key),
      );
      const c = await create();
      await expect.poll(() => seen).toContain(c.key);
      stop();
    });

    it("should receive a controller another client renames", async () => {
      const name = uniqueName("Streamed");
      const c = await create();
      await other.logix.controllers.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.logix.controllers.onSet((controller) =>
        seen.push(controller.name),
      );
      await client.logix.controllers.dispatch(c.key, rename(name));
      await expect.poll(() => seen).toContain(name);
      stop();
    });

    it("should drop a controller another client deletes", async () => {
      const c = await create();
      await other.logix.controllers.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.logix.controllers.onDelete((key) => deleted.push(key));
      await client.logix.controllers.delete(c.key);
      await expect.poll(() => deleted).toContain(c.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a controller in a subscribed search", async () => {
      const token = `logix${Math.random().toString(36).slice(2)}`;
      const c = await create(token);
      const params = { searchTerm: token, types: ["logix_controller" as const] };
      expect(await client.resources.search(params)).toHaveLength(1);
      const list = await subscribeSearch(client, params);
      await client.logix.controllers.dispatch(c.key, rename(`${token} renamed`));
      const key = resource.idToString(logix.controller.resourceID(c.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${token} renamed`);
    });
  });

  describe("group", () => {
    it("should move a controller into a group of its rack and back out", async () => {
      const { key } = await create();
      await expectGroupMove({
        client,
        rack: rack.key,
        records: client.logix.controllers,
        key,
        id: logix.controller.resourceID(key),
      });
    });
  });

  describe("project", () => {
    it("should move a controller into a project and back out", async () => {
      const { key } = await create();
      await expectProjectMove({ client, records: client.logix.controllers, key });
    });
  });
});
