// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError } from "@/index";
import { browseResultZ, browseVariablesResultZ } from "@/opcua/server/browse";
import { createTestClient } from "@/testutil";

const client = createTestClient();

describe("OPC UA server browse", () => {
  it("should read the reply of the Driver as typed nodes", () => {
    const result = browseResultZ.parse({
      channels: [
        {
          nodeId: "ns=2;s=Tank",
          name: "Tank",
          nodeClass: "Variable",
          dataType: "float32",
          isArray: false,
        },
        {
          nodeId: "ns=2;s=Folder",
          name: "Folder",
          nodeClass: "Object",
          dataType: "",
          isArray: false,
          field: "",
        },
      ],
      truncated: true,
    });
    expect(result.truncated).toBe(true);
    expect(result.nodes[0].dataType).toEqual(DataType.FLOAT32);
    expect(result.nodes[0].field).toBe("");
    expect(result.nodes[1].dataType).toBeUndefined();
  });

  it("should read the variables that a search found with their paths", () => {
    const result = browseVariablesResultZ.parse({
      channels: [
        {
          nodeId: "ns=2;s=Tank1.Pressure",
          name: "Pressure",
          nodeClass: "Variable",
          dataType: "float64",
          isArray: false,
          path: ["Tank1", "Pressure"],
        },
      ],
      truncated: false,
      skipped: ["BadNodeIdUnknown"],
    });
    expect(result.variables).toHaveLength(1);
    expect(result.variables[0].dataType).toEqual(DataType.FLOAT64);
    expect(result.variables[0].path).toEqual(["Tank1", "Pressure"]);
    expect(result.truncated).toBe(false);
    expect(result.skipped).toEqual(["BadNodeIdUnknown"]);
  });

  it("should throw a not found error for a server that does not exist", async () => {
    await expect(client.opcua.servers.browse(uuid.create())).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should throw a not found error when the rack has no scan task", async () => {
    const rack = await client.racks.create({ name: "opcua-browse-test" });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: "PLC",
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
    await expect(client.opcua.servers.browse(server)).rejects.toThrow(NotFoundError);
  });

  it("should throw a not found error when variables are searched for a server that does not exist", async () => {
    await expect(client.opcua.servers.browseVariables(uuid.create())).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should throw a not found error when variables are searched on a rack with no scan task", async () => {
    const rack = await client.racks.create({ name: "opcua-browse-variables-test" });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: "PLC",
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
    await expect(client.opcua.servers.browseVariables(server)).rejects.toThrow(
      NotFoundError,
    );
  });
});
