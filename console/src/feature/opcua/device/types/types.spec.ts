// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { v2 } from "@/feature/opcua/device/types/versions";
import { testPropertiesSchema } from "@/platform/device/testutil";

// The raw persisted shape of a v0 device's properties, as stored on the Core before the
// versioned migration existed.
const V0_PROPERTIES = {
  version: "0.0.0",
  connection: {
    endpoint: "opc.tcp://localhost:4840",
    securityMode: "None",
    securityPolicy: "None",
    username: "",
    password: "",
    clientCertificate: "",
    clientPrivateKey: "",
    serverCertificate: "",
  },
  read: { index: 0, channels: {} },
  write: { channels: {} },
};

// OPC UA uses versioned schemas — empty `{}` is not valid for either version.
testPropertiesSchema(
  "OPC UA",
  OPCUA.Device.SCHEMAS.properties,
  OPCUA.Device.ZERO_PROPERTIES,
  [],
  {
    testEmpty: false,
  },
);

describe("OPC UA propertiesZ v0 migration", () => {
  it("should migrate v0 properties through the union", () => {
    const result = OPCUA.Device.SCHEMAS.properties.safeParse(V0_PROPERTIES);
    expect(result.success).toBe(true);
    if (result.success) {
      expect(result.data.version).toBe("2.0.0");
      expect(result.data.read.indexes).toEqual([]);
    }
  });

  it("should migrate v0 read.index into read.indexes", () => {
    const v0Props = {
      ...V0_PROPERTIES,
      read: { index: 42, channels: { "ns=2;s=Tag1": 100 } },
    };
    const result = OPCUA.Device.SCHEMAS.properties.safeParse(v0Props);
    expect(result.success).toBe(true);
    if (result.success) {
      expect(result.data.version).toBe("2.0.0");
      expect(result.data.read.indexes).toEqual([42]);
      expect(result.data.read.channels).toEqual({ "ns=2;s=Tag1": 100 });
    }
  });
});

describe("OPC UA propertiesZ v1 migration", () => {
  it("should fill defaults for a bare v1 properties object", () => {
    const result = OPCUA.Device.SCHEMAS.properties.safeParse({ version: "1.0.0" });
    expect(result.success).toBe(true);
    if (result.success) {
      expect(result.data.version).toBe("2.0.0");
      expect(result.data.connection.endpoint).toBe("opc.tcp://localhost:4840");
      expect(result.data.connection.certificateValidationDisabled).toBe(false);
      expect(result.data.read).toEqual({ indexes: [], channels: {}, fields: [] });
      expect(result.data.write).toEqual({ channels: {} });
    }
  });
});

describe("OPC UA propertiesZ v2 defaults", () => {
  it("should default certificate validation to enabled", () => {
    const result = OPCUA.Device.SCHEMAS.properties.safeParse({ version: "2.0.0" });
    expect(result.success).toBe(true);
    if (result.success)
      expect(result.data.connection.certificateValidationDisabled).toBe(false);
  });

  it("should give a connection without a node read timeout one of 20 seconds", () => {
    const { readNodeTimeout: _, ...connection } =
      OPCUA.Device.ZERO_PROPERTIES.connection;
    const result = v2.connectionConfigZ.safeParse(connection);
    expect(result.success).toBe(true);
    if (result.success)
      expect(result.data.readNodeTimeout).toEqual(
        Number(TimeSpan.seconds(20).valueOf()),
      );
  });

  it("should refuse a certificate that is not the key of a certificate", () => {
    const result = v2.connectionConfigZ.safeParse({
      ...OPCUA.Device.ZERO_PROPERTIES.connection,
      clientCertificate: "/srv/client.der",
    });
    expect(result.error?.issues.map(({ path }) => path.join("."))).toEqual([
      "clientCertificate",
    ]);
  });
});
