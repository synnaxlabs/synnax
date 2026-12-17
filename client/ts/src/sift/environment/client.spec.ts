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
import { sift } from "@/sift";
import {
  CERTIFICATE,
  createTestClient,
  expectLive,
  recordStream,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const token = (): string => `s${Math.random().toString(36).slice(2, 12)}`;

describe("Sift environment", async () => {
  await client.connect();
  await other.connect();
  const rack = await client.racks.create({
    name: "sift-environment-test",
    integrations: ["sift"],
  });
  const apiKey = await client.secrets.create({
    name: "Sift API key",
    source: "stored",
    value: "sift-key",
  });
  const create = async (name = "Production"): Promise<sift.environment.Environment> =>
    await client.sift.environments.create({
      rack: rack.key,
      name,
      address: { host: "api.siftstack.com" },
      apiKey: apiKey.key,
    });

  describe("create", () => {
    it("should mint a key and store the environment with its defaults", async () => {
      const e = await create();
      expect(e.key).not.toHaveLength(0);
      expect(e.transport).toEqual({
        type: "tls",
        serverTrust: { type: "system_roots" },
      });
      const retrieved = await client.sift.environments.retrieve({ key: e.key });
      expect(retrieved).toEqual(e);
    });

    it("should store an environment with no API key and an error status", async () => {
      const e = await client.sift.environments.create({
        rack: rack.key,
        name: `NoKey-${token()}`,
        address: { host: "api.siftstack.com" },
      });
      const retrieved = await client.sift.environments.retrieve({
        key: e.key,
        includeStatus: true,
      });
      expect(retrieved.apiKey).toBeUndefined();
      expect(retrieved.status?.variant).toBe("error");
      expect(retrieved.status?.message).toBe("API key not set");
    });

    it("should create several environments", async () => {
      const environments = await client.sift.environments.create([
        {
          rack: rack.key,
          name: "A",
          address: { host: "a.example.com" },
          apiKey: apiKey.key,
        },
        {
          rack: rack.key,
          name: "B",
          address: { host: "b.example.com" },
          apiKey: apiKey.key,
        },
      ]);
      expect(environments.map(({ name }) => name)).toEqual(["A", "B"]);
    });

    it("should throw a ValidationError for a rack that does not run Sift", async () => {
      const plain = await client.racks.create({ name: "sift-environment-plain" });
      await expect(
        client.sift.environments.create({
          rack: plain.key,
          name: "Bad",
          address: { host: "api.siftstack.com" },
          apiKey: apiKey.key,
        }),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });

  describe("optimistic writes", () => {
    const WRITE_FAILED = new Error("write failed");
    const fail = () => {
      throw WRITE_FAILED;
    };

    it("should drop the optimistic environment when the write fails", async () => {
      const key = uuid.create();
      await expect(
        client.sift.environments.create(
          {
            key,
            rack: rack.key,
            name: "Optimistic",
            address: { host: "o.example.com" },
            apiKey: apiKey.key,
          },
          { onOptimistic: fail },
        ),
      ).rejects.toBe(WRITE_FAILED);
      expect(client.sift.environments.watch(key).getCached()).toBeUndefined();
    });

    it("should restore the environment when a delete fails", async () => {
      const e = await create();
      await expect(
        client.sift.environments.delete(e.key, { onOptimistic: fail }),
      ).rejects.toBe(WRITE_FAILED);
      expect(expectLive(client.sift.environments.watch(e.key).getCached()).name).toBe(
        e.name,
      );
    });
  });

  describe("retrieve", () => {
    it("should include the status of the environment", async () => {
      const e = await create();
      const retrieved = await client.sift.environments.retrieve({
        key: e.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(sift.environment.resourceID(e.key));
      expect(retrieved.status?.details.environment).toBe(e.key);
    });

    it("should update the status of a cached environment", async () => {
      const e = await create();
      const params = { key: e.key, includeStatus: true };
      onTestFinished(client.sift.environments.watch(params).onChange(() => {}));
      await client.sift.environments.retrieve(params);
      await client.statuses.set({
        owner: sift.environment.resourceID(e.key),
        name: e.name,
        variant: "success",
        message: "Connected",
        time: TimeStamp.now(),
        details: { rack: rack.key, environment: e.key, connected: true },
      });
      await expect
        .poll(() => {
          const cached = client.sift.environments.watch(params).getCached();
          return query.isLive(cached) ? cached.status?.message : undefined;
        })
        .toBe("Connected");
    });

    it("should filter environments by rack", async () => {
      const e = await create();
      const environments = await client.sift.environments.retrieve({ rack: rack.key });
      expect(environments.map(({ key }) => key)).toContain(e.key);
    });

    it("should throw a NotFoundError for a missing environment", async () => {
      await expect(
        client.sift.environments.retrieve({ key: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("dispatch", () => {
    it("should keep edits to different fields from separate dispatches", async () => {
      const e = await create();
      await client.sift.environments.dispatch(
        e.key,
        sift.environment.set({ path: ["name"], value: "Renamed" }),
      );
      await client.sift.environments.dispatch(
        e.key,
        sift.environment.set({ path: ["transport"], value: { type: "plaintext" } }),
      );
      const retrieved = await client.sift.environments.retrieve({ key: e.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.transport).toEqual({ type: "plaintext" });
      expect(retrieved.address).toEqual(e.address);
    });

    it("should deliver a dispatch to another client's cache", async () => {
      const e = await create();
      await other.sift.environments.retrieve({ key: e.key });
      await waitForStreamLive(other.connection);
      await client.sift.environments.dispatch(
        e.key,
        sift.environment.set({ path: ["name"], value: "Remote" }),
      );
      await expect
        .poll(async () => (await other.sift.environments.retrieve({ key: e.key })).name)
        .toBe("Remote");
    });

    it("should set and clear the API key in another client's cache", async () => {
      const e = await create();
      await other.sift.environments.retrieve({ key: e.key });
      await waitForStreamLive(other.connection);
      const apiKeyOf = async () =>
        (await other.sift.environments.retrieve({ key: e.key })).apiKey;
      await client.sift.environments.dispatch(
        e.key,
        sift.environment.set({ path: ["api_key"], value: null }),
      );
      await expect.poll(apiKeyOf).toBeUndefined();
      await client.sift.environments.dispatch(
        e.key,
        sift.environment.set({ path: ["api_key"], value: apiKey.key }),
      );
      await expect.poll(apiKeyOf).toBe(apiKey.key);
    });

    it("should set and clear the client certificate in both sessions", async () => {
      const e = await create();
      const certificate = await client.certificates.create({
        name: "Client",
        source: "stored",
        ...CERTIFICATE,
      });
      await other.sift.environments.retrieve({ key: e.key });
      await waitForStreamLive(other.connection);
      const local = client.sift.environments.watch(e.key);
      const remote = other.sift.environments.watch(e.key);
      const setCertificate = async (
        value: string | null | undefined,
      ): Promise<void> => {
        await client.sift.environments.dispatch(
          e.key,
          sift.environment.set({ path: ["transport", "client_certificate"], value }),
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

    it("should set and clear the port of the address in both sessions", async () => {
      const e = await create();
      await other.sift.environments.retrieve({ key: e.key });
      await waitForStreamLive(other.connection);
      const local = client.sift.environments.watch(e.key);
      const remote = other.sift.environments.watch(e.key);
      const setPort = async (port: number | null | undefined): Promise<void> => {
        await client.sift.environments.dispatch(
          e.key,
          sift.environment.set({ path: ["address", "port"], value: port }),
        );
        const expected = { host: e.address.host, port: port ?? undefined };
        expect(expectLive(local.getCached()).address).toEqual(expected);
        await expect
          .poll(() => expectLive(remote.getCached()).address)
          .toEqual(expected);
      };
      await setPort(8443);
      await setPort(undefined);
      await setPort(9443);
      await setPort(null);
    });

    it.each([0, 65536])(
      "should refuse a port of %d and keep the cached address",
      async (port) => {
        const e = await create();
        const live = client.sift.environments.watch(e.key);
        const sent = client.sift.environments.dispatch(
          e.key,
          sift.environment.set({ path: ["address", "port"], value: port }),
        );
        expect(expectLive(live.getCached()).address).toEqual(e.address);
        await expect(sent).rejects.toThrow("Failed to parse address");
        expect(expectLive(live.getCached()).address).toEqual(e.address);
      },
    );

    it("should throw a ValidationError for an invalid result", async () => {
      const e = await create();
      await expect(
        client.sift.environments.dispatch(
          e.key,
          sift.environment.set({ path: ["address", "host"], value: "" }),
        ),
      ).rejects.toSatisfy(ValidationError.matches);
    });

    it("should throw a NotFoundError for a missing environment", async () => {
      await expect(
        client.sift.environments.dispatch(
          uuid.create(),
          sift.environment.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the environment", async () => {
      const e = await create();
      await client.sift.environments.delete(e.key);
      await expect(client.sift.environments.retrieve({ key: e.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("cache", () => {
    it("should receive an environment another client creates", async () => {
      await waitForStreamLive(other.connection);
      const seen: string[] = [];
      const stop = other.sift.environments.onSet((e) => seen.push(e.key));
      const e = await create();
      await expect.poll(() => seen).toContain(e.key);
      stop();
    });

    it("should drop an environment another client deletes", async () => {
      const e = await create();
      await other.sift.environments.retrieve({ key: e.key });
      await waitForStreamLive(other.connection);
      const deleted: string[] = [];
      const stop = other.sift.environments.onDelete((key) => deleted.push(key));
      await client.sift.environments.delete(e.key);
      await expect.poll(() => deleted).toContain(e.key);
      stop();
    });
  });

  describe("resource search", () => {
    it("should rename an environment in a subscribed search", async () => {
      const name = token();
      const e = await create(name);
      const types: resource.Type[] = ["sift_environment"];
      const list = client.resources.watch({ searchTerm: name, types });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      const stream = await recordStream(client, [sift.environment.SET_CHANNEL_NAME]);
      await client.sift.environments.dispatch(
        e.key,
        sift.environment.set({ path: ["name"], value: `${name} renamed` }),
      );
      const key = resource.idToString(sift.environment.resourceID(e.key));
      await stream.check(
        expect
          .poll(() => list.getCached()?.records.find((r) => r.key === key)?.name)
          .toBe(`${name} renamed`),
      );
    });
  });

  describe("group", () => {
    it("should move a environment into a group of its rack and back out", async () => {
      const rackID = { type: "rack" as const, key: String(rack.key) };
      const g = await client.groups.create({ name: "Pumps", parent: rackID });
      const { key } = await create();
      const id = sift.environment.resourceID(key);
      await client.batch.send(
        client.groups.moveRequests([id], group.resourceID(g.key)),
      );
      expect((await client.sift.environments.retrieve({ key })).group).toEqual(g.key);
      const grouped = await client.sift.environments.retrieve({
        where: { groups: [g.key] },
      });
      expect(grouped.map((r) => r.key)).toEqual([key]);
      const loose = await client.sift.environments.retrieve({
        where: { rack: { eq: rack.key }, grouped: false },
      });
      expect(loose.map((r) => r.key)).not.toContain(key);
      await client.batch.send(client.groups.moveRequests([id], rackID));
      expect((await client.sift.environments.retrieve({ key })).group).toBeUndefined();
    });
  });
});
