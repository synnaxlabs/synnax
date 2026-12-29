// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished } from "vitest";

import { http } from "@/http";
import type { query } from "@/query";
import { serial } from "@/serial";
import { createTestClient, waitForStreamLive } from "@/testutil";

const client = createTestClient();

describe("statused.Client", async () => {
  const rack = await client.racks.create({ name: "statused-client-test" });
  const createPort = async (): Promise<serial.port.Port> =>
    await client.serial.ports.create({
      rack: rack.key,
      name: uniqueName("Scale"),
      path: "/dev/ttyUSB0",
      line: { baudRate: 9600 },
    });
  const createServer = async (): Promise<http.server.Server> =>
    await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("Weather API"),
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
});
