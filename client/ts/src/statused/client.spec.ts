// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFinished } from "vitest";

import { http } from "@/http";
import type { query } from "@/query";
import { serial } from "@/serial";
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
    it("should put the status of a keyed create into the status table", async () => {
      const port = await createPort();
      expect(port.status).toBeDefined();
      expect(client.statuses.ownedBy(serial.port.resourceID(port.key))).toEqual(
        port.status,
      );
    });

    it("should put the status of an unkeyed create into the status table", async () => {
      const server = await createServer();
      expect(server.status).toBeDefined();
      expect(client.statuses.ownedBy(http.server.resourceID(server.key))).toEqual(
        server.status,
      );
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
});
