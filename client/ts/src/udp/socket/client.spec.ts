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
import { createTestClient, expectLive } from "@/testutil";
import { udp } from "@/udp";

const client = createTestClient();

/** The endpoints of every socket the spec creates. */
const createEndpoints = (): Pick<udp.socket.New, "local" | "remote"> => ({
  local: { host: "0.0.0.0", port: 5000 },
  remote: { host: "10.0.0.2", port: 5001 },
});

describe("UDP socket", async () => {
  const rack = await client.racks.create({ name: "udp-socket-test" });
  const createNew = (name = "Telemetry"): udp.socket.New => ({
    rack: rack.key,
    name,
    ...createEndpoints(),
  });
  const create = async (name?: string): Promise<udp.socket.Socket> =>
    await client.udp.sockets.create(createNew(name));

  describe("create", () => {
    it("should mint a key and store the socket", async () => {
      const s = await create();
      expect(s.key).not.toBe("");
      expect(await client.udp.sockets.retrieve({ key: s.key })).toEqual(s);
    });

    it("should create several sockets", async () => {
      const sockets = await client.udp.sockets.create([createNew("A"), createNew("B")]);
      expect(sockets.map((s) => s.name)).toEqual(["A", "B"]);
    });

    it("should apply a dispatch sent right after the create", async () => {
      const key = uuid.create();
      const created = client.udp.sockets.create(
        { ...createNew(), key },
        { onOptimistic: async () => await sleep.sleep(TimeSpan.milliseconds(50)) },
      );
      const renamed = client.udp.sockets.dispatch(
        key,
        udp.socket.set({ path: ["name"], value: "Right after" }),
      );
      await created;
      await renamed;
      const retrieved = await client.udp.sockets.retrieve({ key });
      expect(retrieved.name).toBe("Right after");
    });

    it("should throw a ValidationError for a key that another socket holds", async () => {
      const s = await create();
      await expect(
        client.udp.sockets.create({ ...s, name: "Other" }),
      ).rejects.toSatisfy(ValidationError.matches);
      const retrieved = await client.udp.sockets.retrieve({ key: s.key });
      expect(retrieved.name).toBe(s.name);
    });

    it("should throw a ValidationError for a missing rack", async () => {
      await expect(
        client.udp.sockets.create({ ...createNew(), rack: 999_999 }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the socket", async () => {
      const s = await create();
      const retrieved = await client.udp.sockets.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(udp.socket.resourceID(s.key));
    });

    it("should filter sockets by rack", async () => {
      const s = await create();
      const sockets = await client.udp.sockets.retrieve({ rack: rack.key });
      expect(sockets.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing socket", async () => {
      await expect(client.udp.sockets.retrieve({ key: uuid.create() })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic socket when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.udp.sockets.create({ ...createNew(), key }, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.udp.sockets.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the socket when a delete fails", async () => {
      const s = await create();
      await expect(
        client.udp.sockets.delete(s.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.udp.sockets.watch(s.key).getCached()).name).toBe(s.name);
    });
  });

  describe("dispatch", () => {
    it("should apply the actions to the cached socket before the Core replies", async () => {
      const s = await create();
      await client.udp.sockets.retrieve({ key: s.key });
      const sent = client.udp.sockets.dispatch(
        s.key,
        udp.socket.set({ path: ["name"], value: "Pending" }),
      );
      expect(expectLive(client.udp.sockets.watch(s.key).getCached()).name).toBe(
        "Pending",
      );
      await sent;
    });

    it("should roll the cached socket back when the Core refuses", async () => {
      const s = await create();
      await client.udp.sockets.retrieve({ key: s.key });
      await expect(
        client.udp.sockets.dispatch(
          s.key,
          udp.socket.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.udp.sockets.watch(s.key).getCached()).name).toBe(s.name);
    });

    it("should refuse an action the cached socket cannot hold", async () => {
      const s = await create();
      await client.udp.sockets.retrieve({ key: s.key });
      await expect(
        client.udp.sockets.dispatch(
          s.key,
          udp.socket.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow();
      expect((await client.udp.sockets.retrieve({ key: s.key })).key).toBe(s.key);
    });

    it("should apply the actions and keep the other fields", async () => {
      const s = await create();
      await client.udp.sockets.dispatch(
        s.key,
        udp.socket.set({ path: ["name"], value: "Renamed" }),
      );
      const retrieved = await client.udp.sockets.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved).toMatchObject(createEndpoints());
    });

    it("should throw a NotFoundError for a missing socket", async () => {
      await expect(
        client.udp.sockets.dispatch(
          uuid.create(),
          udp.socket.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the socket", async () => {
      const s = await create();
      await client.udp.sockets.delete(s.key);
      await expect(client.udp.sockets.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });
});
