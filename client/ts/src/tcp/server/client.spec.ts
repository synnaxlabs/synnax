// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sleep, TimeSpan, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError, ValidationError } from "@/index";
import { tcp } from "@/tcp";
import { createTestClient, expectLive } from "@/testutil";

const client = createTestClient();

describe("TCP server", async () => {
  const rack = await client.racks.create({ name: "tcp-server-test" });
  const createNew = (name = "PLC"): tcp.server.New => ({
    rack: rack.key,
    name,
    address: { host: "10.0.0.2", port: 502 },
  });
  const create = async (name?: string): Promise<tcp.server.Server> =>
    await client.tcp.servers.create(createNew(name));

  describe("create", () => {
    it("should mint a key and store the server", async () => {
      const s = await create();
      expect(s.key).not.toBe("");
      expect(await client.tcp.servers.retrieve({ key: s.key })).toEqual(s);
    });

    it("should create several servers", async () => {
      const servers = await client.tcp.servers.create([createNew("A"), createNew("B")]);
      expect(servers.map((s) => s.name)).toEqual(["A", "B"]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.tcp.servers.create(
        { ...createNew(), key },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.tcp.servers.dispatch(
        key,
        tcp.server.set({ path: ["name"], value: "Right after" }),
      );
      await created;
      await renamed;
      const retrieved = await client.tcp.servers.retrieve({ key });
      expect(retrieved.name).toBe("Right after");
    });

    it("should throw a ValidationError for a key that another server holds", async () => {
      const s = await create();
      await expect(
        client.tcp.servers.create({ ...s, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.tcp.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.tcp.servers.create({ ...createNew(), rack: 999_999 }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the server", async () => {
      const s = await create();
      const retrieved = await client.tcp.servers.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(tcp.server.resourceID(s.key));
    });

    it("should filter servers by rack", async () => {
      const s = await create();
      const servers = await client.tcp.servers.retrieve({ rack: rack.key });
      expect(servers.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(client.tcp.servers.retrieve({ key: uuid.create() })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic server when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.tcp.servers.create({ ...createNew(), key }, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.tcp.servers.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the server when a delete fails", async () => {
      const s = await create();
      await expect(
        client.tcp.servers.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.tcp.servers.watch(s.key).getCached()).name).toBe(s.name);
    });
  });

  describe("dispatch", () => {
    it("should apply the actions to the cached server before the Core replies", async () => {
      const s = await create();
      await client.tcp.servers.retrieve({ key: s.key });
      const sent = client.tcp.servers.dispatch(
        s.key,
        tcp.server.set({ path: ["name"], value: "Pending" }),
      );
      expect(expectLive(client.tcp.servers.watch(s.key).getCached()).name).toBe(
        "Pending",
      );
      await sent;
    });

    it("should roll the cached server back when the Core refuses", async () => {
      const s = await create();
      await client.tcp.servers.retrieve({ key: s.key });
      await expect(
        client.tcp.servers.dispatch(
          s.key,
          tcp.server.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.tcp.servers.watch(s.key).getCached()).name).toBe(s.name);
    });

    it("should refuse an action the cached server cannot hold", async () => {
      const s = await create();
      await client.tcp.servers.retrieve({ key: s.key });
      await expect(
        client.tcp.servers.dispatch(
          s.key,
          tcp.server.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      expect((await client.tcp.servers.retrieve({ key: s.key })).key).toBe(s.key);
    });

    it("should apply the actions and keep the other fields", async () => {
      const s = await create();
      await client.tcp.servers.dispatch(s.key, [
        tcp.server.set({ path: ["name"], value: "Renamed" }),
        tcp.server.set({ path: ["address", "port"], value: 503 }),
      ]);
      const retrieved = await client.tcp.servers.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.address).toEqual({ host: "10.0.0.2", port: 503 });
      expect(retrieved.rack).toBe(rack.key);
    });

    it("should throw a NotFoundError for a missing server", async () => {
      await expect(
        client.tcp.servers.dispatch(
          uuid.create(),
          tcp.server.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the server", async () => {
      const s = await create();
      await client.tcp.servers.delete(s.key);
      await expect(client.tcp.servers.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });
});
