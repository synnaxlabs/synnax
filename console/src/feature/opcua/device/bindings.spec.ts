// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { createOPCDevice } from "@/feature/opcua/testutil";
import { Device } from "@/platform/device";

const client = createTestClient();

describe("OPCUA.Device bindings with generic devices", () => {
  it("should write bindings and keep a property that another write changed", async () => {
    const dev = await createOPCDevice(client);
    const target = await OPCUA.Device.retrieveTarget(client, dev.key);
    expect(target.name).toBe(dev.name);
    expect(target.rack).toBe(dev.rack);
    const endpoint = "opc.tcp://bench:4841";
    await Device.setProperties(
      client,
      {
        key: dev.key,
        properties: {
          ...dev.properties,
          connection: { ...dev.properties.connection, endpoint },
        },
      },
      dev.properties,
      OPCUA.Device.SCHEMAS,
    );
    const after = deep.copy(target.bindings);
    OPCUA.Device.bindRead(after, { nodeId: "i=2258", field: "", channel: 0 }, 12);
    OPCUA.Device.bindCommand(after, { nodeId: "i=85", cmdChannel: 0 }, 13);
    await OPCUA.Device.writeBindings(client, dev.key, target.bindings, after);
    const stored = await client.devices.retrieve({
      key: dev.key,
      schemas: OPCUA.Device.SCHEMAS,
    });
    expect(stored.properties.connection.endpoint).toBe(endpoint);
    const reread = await OPCUA.Device.retrieveTarget(client, dev.key);
    expect(reread.bindings).toEqual(after);
  });
});
