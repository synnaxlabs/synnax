// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { group } from "@/group";
import { NotFoundError, ValidationError } from "@/index";
import { query } from "@/query";
import { resource } from "@/resource";
import { rtsp } from "@/rtsp";
import {
  CERTIFICATE,
  createTestClient,
  expectLive,
  subscribeSearch,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const token = (): string => `c${Math.random().toString(36).slice(2, 12)}`;

describe("RTSP camera", async () => {
  await client.connect();
  await other.connect();
  const rack = await client.racks.create({
    name: "rtsp-camera-test",
    integrations: ["rtsp"],
  });
  const create = async (name = "Test Stand"): Promise<rtsp.camera.Camera> =>
    await client.rtsp.cameras.create({
      rack: rack.key,
      name,
      address: { host: "camera.example.com" },
    });

  describe("create", () => {
    it("should mint a key and store the camera with its defaults", async () => {
      const c = await create();
      expect(c.key).not.toHaveLength(0);
      expect(c.transport).toEqual({ type: "plaintext" });
      expect(c.auth).toEqual({ type: "none" });
      const retrieved = await client.rtsp.cameras.retrieve({ key: c.key });
      expect(retrieved).toEqual(c);
    });

    it("should create several cameras", async () => {
      const cameras = await client.rtsp.cameras.create([
        { rack: rack.key, name: "A", address: { host: "a.example.com" } },
        { rack: rack.key, name: "B", address: { host: "b.example.com" } },
      ]);
      expect(cameras.map(({ name }) => name)).toEqual(["A", "B"]);
    });

    it("should throw a ValidationError for a rack that does not run RTSP", async () => {
      const plain = await client.racks.create({ name: "rtsp-camera-plain" });
      await expect(
        client.rtsp.cameras.create({
          rack: plain.key,
          name: "Bad",
          address: { host: "camera.example.com" },
        }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("user name", () => {
    it("should refuse a user name with a colon", async () => {
      await expect(
        client.rtsp.cameras.create({
          rack: rack.key,
          name: "Colon",
          address: { host: "camera.example.com" },
          auth: { type: "username", username: "a:b" },
        }),
      ).rejects.toThrow("User name must not be empty or hold a colon");
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic camera when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.rtsp.cameras.create(
          {
            key,
            rack: rack.key,
            name: "Optimistic",
            address: { host: "o.example.com" },
          },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.rtsp.cameras.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the camera when a delete fails", async () => {
      const c = await create();
      await expect(
        client.rtsp.cameras.delete(c.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.rtsp.cameras.watch(c.key).getCached()).name).toBe(
        c.name,
      );
    });
  });

  describe("retrieve", () => {
    it("should include the status of the camera", async () => {
      const c = await create();
      const retrieved = await client.rtsp.cameras.retrieve({
        key: c.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(rtsp.camera.resourceID(c.key));
      expect(retrieved.status?.details.camera).toBe(c.key);
    });

    it("should update the status of a cached camera", async () => {
      const c = await create();
      const params = { key: c.key, includeStatus: true };
      onTestFinished(client.rtsp.cameras.watch(params).onChange(() => {}));
      await client.rtsp.cameras.retrieve(params);
      await client.statuses.set({
        owner: rtsp.camera.resourceID(c.key),
        name: c.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, camera: c.key, connected: true },
      });
      await expect
        .poll(() => {
          const cached = client.rtsp.cameras.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should filter cameras by rack", async () => {
      const c = await create();
      const cameras = await client.rtsp.cameras.retrieve({ rack: rack.key });
      expect(cameras.map(({ key }) => key)).toContain(c.key);
    });

    it("should throw a NotFoundError for a missing camera", async () => {
      await expect(
        client.rtsp.cameras.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should set and clear the port of the address in both sessions", async () => {
      const c = await create();
      await other.rtsp.cameras.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      const local = client.rtsp.cameras.watch(c.key);
      const remote = other.rtsp.cameras.watch(c.key);
      const setPort = async (port: number | null | undefined): Promise<void> => {
        await client.rtsp.cameras.dispatch(
          c.key,
          rtsp.camera.set({ path: ["address", "port"], value: port }),
        );
        const expected = { host: c.address.host, port: port ?? undefined };
        expect(expectLive(local.getCached()).address).toEqual(expected);
        await expect
          .poll(() => expectLive(remote.getCached()).address)
          .toEqual(expected);
      };
      await setPort(8554);
      await setPort(undefined);
      await setPort(10554);
      await setPort(null);
    });

    it.each([0, 65536])(
      "should refuse a port of %d and keep the cached address",
      async (port) => {
        const c = await create();
        const live = client.rtsp.cameras.watch(c.key);
        const sent = client.rtsp.cameras.dispatch(
          c.key,
          rtsp.camera.set({ path: ["address", "port"], value: port }),
        );
        expect(expectLive(live.getCached()).address).toEqual(c.address);
        await expect(sent).rejects.toThrow("Failed to parse address");
        expect(expectLive(live.getCached()).address).toEqual(c.address);
      },
    );

    it("should set and clear the client certificate in both sessions", async () => {
      const c = await create();
      const certificate = await client.certificates.create({
        name: "Client",
        source: "stored",
        ...CERTIFICATE,
      });
      await client.rtsp.cameras.dispatch(
        c.key,
        rtsp.camera.set({
          path: ["transport"],
          value: { type: "tls", server_trust: { type: "system_roots" } },
        }),
      );
      await other.rtsp.cameras.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      const local = client.rtsp.cameras.watch(c.key);
      const remote = other.rtsp.cameras.watch(c.key);
      const setCertificate = async (
        value: string | null | undefined,
      ): Promise<void> => {
        await client.rtsp.cameras.dispatch(
          c.key,
          rtsp.camera.set({ path: ["transport", "client_certificate"], value }),
        );
        const expected = {
          type: "tls",
          serverTrust: { type: "system_roots" },
          clientCertificate: value ?? undefined,
        };
        expect(expectLive(local.getCached()).transport).toEqual(expected);
        await expect
          .poll(() => expectLive(remote.getCached()).transport)
          .toEqual(expected);
      };
      await setCertificate(certificate.key);
      await setCertificate(undefined);
      await setCertificate(certificate.key);
      await setCertificate(null);
    });

    it("should keep edits to different fields from separate dispatches", async () => {
      const c = await create();
      await client.rtsp.cameras.dispatch(
        c.key,
        rtsp.camera.set({ path: ["name"], value: "Renamed" }),
      );
      await client.rtsp.cameras.dispatch(
        c.key,
        rtsp.camera.set({
          path: ["transport"],
          value: { type: "tls", server_trust: { type: "system_roots" } },
        }),
      );
      const retrieved = await client.rtsp.cameras.retrieve({ key: c.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.transport).toMatchObject({ type: "tls" });
      expect(retrieved.address).toEqual(c.address);
    });

    it("should set and clear the password in both sessions", async () => {
      const c = await create();
      const password = await client.secrets.create({
        name: "RTSP password",
        source: "stored",
        value: "camera-password",
      });
      await client.rtsp.cameras.dispatch(
        c.key,
        rtsp.camera.set({
          path: ["auth"],
          value: { type: "username", username: "reader" },
        }),
      );
      await other.rtsp.cameras.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      const local = client.rtsp.cameras.watch(c.key);
      const remote = other.rtsp.cameras.watch(c.key);
      const setPassword = async (value: string | null | undefined): Promise<void> => {
        await client.rtsp.cameras.dispatch(
          c.key,
          rtsp.camera.set({ path: ["auth", "password"], value }),
        );
        const expected = {
          type: "username",
          username: "reader",
          password: value ?? undefined,
        };
        expect(expectLive(local.getCached()).auth).toEqual(expected);
        await expect.poll(() => expectLive(remote.getCached()).auth).toEqual(expected);
      };
      await setPassword(password.key);
      await setPassword(undefined);
      await setPassword(password.key);
      await setPassword(null);
    });

    it("should bind the streams of the camera to channels", async () => {
      const [main, sub] = await client.channels.create([
        { name: `rtsp_main_${token()}`, dataType: "uint8", virtual: true },
        { name: `rtsp_sub_${token()}`, dataType: "uint8", virtual: true },
      ]);
      const c = await create();
      const reads = [
        { key: "main", path: "/Streaming/Channels/101", channel: main.key },
        { key: "sub", path: "/cam/realmonitor?channel=1&subtype=1", channel: sub.key },
      ];
      await client.rtsp.cameras.dispatch(
        c.key,
        rtsp.camera.set({ path: ["reads"], value: reads }),
      );
      expect((await client.rtsp.cameras.retrieve({ key: c.key })).reads).toEqual(reads);
      await expect(client.channels.delete(main.key)).rejects.toThrow(
        "because rtsp_camera Test Stand uses it as its reads.channel",
      );
    });

    it("should refuse two reads of one path", async () => {
      const [a, b] = await client.channels.create([
        { name: `rtsp_a_${token()}`, dataType: "uint8", virtual: true },
        { name: `rtsp_b_${token()}`, dataType: "uint8", virtual: true },
      ]);
      const c = await create();
      const sent = client.rtsp.cameras.dispatch(
        c.key,
        rtsp.camera.set({
          path: ["reads"],
          value: [
            { key: "a", path: "/live", channel: a.key },
            { key: "b", path: "/live", channel: b.key },
          ],
        }),
      );
      await expect(sent).rejects.toThrow("duplicates the read of /live");
      expect((await client.rtsp.cameras.retrieve({ key: c.key })).reads).toEqual([]);
    });

    it("should deliver a dispatch to another client's cache", async () => {
      const c = await create();
      await other.rtsp.cameras.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      await client.rtsp.cameras.dispatch(
        c.key,
        rtsp.camera.set({ path: ["name"], value: "Remote" }),
      );
      await expect
        .poll(async () => (await other.rtsp.cameras.retrieve({ key: c.key })).name)
        .toBe("Remote");
    });

    it("should throw a ValidationError for an invalid result", async () => {
      const c = await create();
      await expect(
        client.rtsp.cameras.dispatch(
          c.key,
          rtsp.camera.set({ path: ["address", "host"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a NotFoundError for a missing camera", async () => {
      await expect(
        client.rtsp.cameras.dispatch(
          uuid.create(),
          rtsp.camera.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should restore the cached camera when a dispatch fails", async () => {
      const c = await create();
      await expect(
        client.rtsp.cameras.dispatch(
          c.key,
          rtsp.camera.set({ path: ["name"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
      expect(expectLive(client.rtsp.cameras.watch(c.key).getCached()).name).toBe(
        c.name,
      );
    });

    it("should throw before sending a set of the key", async () => {
      const c = await create();
      await expect(
        client.rtsp.cameras.dispatch(c.key, [
          rtsp.camera.set({ path: ["name"], value: "Unsent" }),
          rtsp.camera.set({ path: ["key"], value: uuid.create() }),
        ]),
      ).rejects.toThrow('no editable field at "key"');
      expect((await client.rtsp.cameras.retrieve({ key: c.key })).name).toBe(c.name);
    });

    it("should throw before sending a remove of a field the camera requires", async () => {
      const c = await create();
      await expect(
        client.rtsp.cameras.dispatch(
          c.key,
          rtsp.camera.remove({ path: [], key: "auth" }),
        ),
      ).rejects.toThrow("Failed to parse auth");
      expect((await client.rtsp.cameras.retrieve({ key: c.key })).name).toBe(c.name);
    });
  });

  describe("delete", () => {
    it("should delete the camera", async () => {
      const c = await create();
      await client.rtsp.cameras.delete(c.key);
      await expect(client.rtsp.cameras.retrieve({ key: c.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive a camera another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.rtsp.cameras.onSet((c) => seen.push(c.key));
      const c = await create();
      await expect.poll(() => seen).toContain(c.key);
      stop();
    });

    it("should drop a camera another client deletes", async () => {
      const c = await create();
      await other.rtsp.cameras.retrieve({ key: c.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.rtsp.cameras.onDelete((key) => deleted.push(key));
      await client.rtsp.cameras.delete(c.key);
      await expect.poll(() => deleted).toContain(c.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename a camera in a subscribed search", async () => {
      const name = token();
      const c = await create(name);
      const types: resource.Type[] = ["rtsp_camera"];
      const list = await subscribeSearch(client, { searchTerm: name, types });
      await client.rtsp.cameras.dispatch(
        c.key,
        rtsp.camera.set({ path: ["name"], value: `${name} renamed` }),
      );
      const key = resource.idToString(rtsp.camera.resourceID(c.key));
      await expect
        .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
        .toBe(`${name} renamed`);
    });
  });

  describe("group", () => {
    it("should move a camera into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Test bay", parent: rackID });
      const { key } = await create();
      const id = rtsp.camera.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.rtsp.cameras.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.rtsp.cameras.retrieve({
        where: { groups: [g.key] },
      });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.rtsp.cameras.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.rtsp.cameras.retrieve({ key })).group).toBeUndefined();
    });
  });
});
