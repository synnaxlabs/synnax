// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { describe, expect, it, onTestFinished } from "vitest";
import * as z from "zod";

import { http } from "@/http";
import { query } from "@/query";
import { serial } from "@/serial";
import { status } from "@/status";
import { createTestClient } from "@/testutil";

const client = createTestClient();

describe("statused.Client", async () => {
  const rack = await client.racks.create({ name: "statused-client-test" });
  const createPort = async (): Promise<serial.port.Port> =>
    await client.serial.ports.create({
      rack: rack.key,
      name: "Scale",
      path: "/dev/ttyUSB0",
      line: { baudRate: 9600 },
    });
  const createServer = async (): Promise<http.server.Server> =>
    await client.http.servers.create({
      rack: rack.key,
      name: "Weather API",
      address: { host: "weather.example.com" },
    });

  describe("create", () => {
    it("should leave the status of a keyed create to a later retrieve", async () => {
      const port = await createPort();
      expect(port.status).toBeUndefined();
      const retrieved = await client.serial.ports.retrieve({
        key: port.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(serial.port.resourceID(port.key));
    });

    it("should leave the status of an unkeyed create to a later retrieve", async () => {
      const server = await createServer();
      expect(server.status).toBeUndefined();
      const retrieved = await client.http.servers.retrieve({
        key: server.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(http.server.resourceID(server.key));
    });
  });

  describe("onSet", () => {
    it("should pass where the set came from and whether it is new", async () => {
      const seen: [string, query.SetOrigin, boolean][] = [];
      onTestFinished(
        client.serial.ports.onSet((port, origin, added) =>
          seen.push([port.key, origin, added]),
        ),
      );
      const port = await createPort();
      expect(seen).toContainEqual([port.key, "local", true]);
    });
  });

  describe("createParsed", () => {
    const inputZ = z.object({ server: http.server.serverZ, note: z.string() });
    type Input = z.infer<typeof inputZ>;

    /** A client whose create route takes a note beside each server. */
    class NotedServers extends http.server.Client {
      async createNoted(crude: http.server.New, note: string) {
        const server = http.server.serverZ.parse(crude);
        return await this.createParsed([server], [{ server, note }], inputZ, {});
      }
    }

    /**
     * @returns servers on a fake Core that answers each create with answer, and the
     * bodies of the create requests it got.
     */
    const createNoted = (answer: (inputs: Input[]) => Promise<unknown>) => {
      const bodies: unknown[] = [];
      const unary: UnaryClient = {
        use: () => {},
        send: async <RQ extends z.ZodType, RS extends z.ZodType = RQ>(
          target: string,
          req: z.input<RQ> | z.infer<RQ>,
          reqSchema: RQ,
          resSchema: RS,
        ): Promise<z.infer<RS>> => {
          if (target !== "/http/server/create")
            throw new Error(`unexpected request to ${target}`);
          const body = reqSchema.parse(req) as { servers: Input[] };
          bodies.push(body);
          return resSchema.parse(await answer(body.servers));
        },
      };
      const cache = new query.Cache({ openStreamer: null });
      onTestFinished(async () => await cache.close());
      const statuses = new status.Client({ unary, cache });
      return { servers: new NotedServers({ unary, cache, statuses }), bodies };
    };

    const cachedName = (servers: NotedServers, key: http.server.Key) => {
      const cached = servers.watch(key).getCached();
      return query.isLive(cached) ? cached.name : undefined;
    };

    const SERVER: http.server.New = {
      rack: 1,
      name: "Weather API",
      address: { host: "weather.example.com" },
    };

    it("should send the inputs and cache the servers the Core answers", async () => {
      const { servers, bodies } = createNoted(async (inputs) => ({
        servers: inputs.map(({ server }) => ({ ...server, name: "Answered" })),
      }));
      const [created] = await servers.createNoted(SERVER, "first");
      expect(bodies).toHaveLength(1);
      expect(bodies[0]).toMatchObject({
        servers: [{ server: { name: "Weather API" }, note: "first" }],
      });
      expect(created.name).toEqual("Answered");
      expect(cachedName(servers, created.key)).toEqual("Answered");
    });

    it("should cache the server until the Core answers, and drop it on a refusal", async () => {
      let refuse: (err: Error) => void = () => {};
      const { servers } = createNoted(
        async () =>
          await new Promise((_, reject) => {
            refuse = reject;
          }),
      );
      const server = http.server.serverZ.parse(SERVER);
      const pending = servers.createNoted(server, "refused");
      await expect.poll(() => cachedName(servers, server.key)).toEqual("Weather API");
      refuse(new Error("refused"));
      await expect(pending).rejects.toThrow("refused");
      expect(cachedName(servers, server.key)).toBeUndefined();
    });
  });
});
