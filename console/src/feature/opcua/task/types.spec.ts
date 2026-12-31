// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { OPCUA } from "@/feature/opcua";

describe("OPC UA Write Task Types", () => {
  it("should validate the write config", () => {
    const config = {
      channels: [
        {
          cmdChannel: 432,
          dataType: "float",
          disabled: false,
          key: "432",
          nodeID: "1",
          name: "test",
          nodeName: "test",
        },
      ],
      device: uuid.create(),
    };
    const result = OPCUA.Task.WRITE_SCHEMAS.config.safeParse(config);
    expect(result.success).toBe(true);
    expect(result.data?.channels[0].cmdChannel).toBe(432);
  });
});

describe("OPC UA Read Task Config Validation", () => {
  const createConfig = (channels: Partial<OPCUA.Task.ReadChannel>[]) => ({
    device: uuid.create(),
    sampling: { type: "unary" },
    sampleRate: 50,
    streamRate: 25,
    channels: channels.map((overrides, i) => ({
      key: `k${i}`,
      nodeID: `ns=1;s=n${i}`,
      nodeName: `n${i}`,
      channel: 0,
      disabled: false,
      dataType: "float32",
      name: "",
      ...overrides,
    })),
  });

  it("should accept a valid config", () => {
    expect(z.validate(OPCUA.Task.READ_SCHEMAS.config, createConfig([{}, {}]))).toBe(
      true,
    );
  });

  it("should warn at each node ID used by multiple channels", () => {
    const result = OPCUA.Task.deployReadConfigZ.safeParse(
      createConfig([{ nodeID: "ns=1;s=dup" }, { nodeID: "ns=1;s=dup" }]),
    );
    expect(result.success).toBe(false);
    expect(result.error?.issues).toEqual(
      [0, 1].map((i) =>
        expect.objectContaining({
          path: ["channels", i, "nodeID"],
          message: "This node ID has already been used elsewhere in the configuration",
          params: { variant: "warning" },
        }),
      ),
    );
  });

  it("should accept channels that read different fields of one node", () => {
    const result = OPCUA.Task.deployReadConfigZ.safeParse(
      createConfig([
        { nodeID: "ns=1;s=motor", field: "Speed" },
        { nodeID: "ns=1;s=motor", field: "Position.Y" },
      ]),
    );
    expect(result.success).toBe(true);
  });

  it("should warn at each channel that reads the same field of one node", () => {
    const result = OPCUA.Task.deployReadConfigZ.safeParse(
      createConfig([
        { nodeID: "ns=1;s=motor", field: "Speed" },
        { nodeID: "ns=1;s=motor", field: "Speed" },
      ]),
    );
    expect(result.error?.issues).toEqual(
      [0, 1].map((i) =>
        expect.objectContaining({
          path: ["channels", i, "nodeID"],
          message: "This field has already been used elsewhere in the configuration",
        }),
      ),
    );
  });

  it("should reject an array size larger than the sample rate", () => {
    const config = {
      ...createConfig([{}]),
      sampling: { type: "array", size: 100 },
    };
    const result = OPCUA.Task.deployReadConfigZ.safeParse(config);
    expect(result.success).toBe(false);
    expect(
      result.error?.issues.some(({ message }) =>
        message.includes("Sample rate must be greater than or equal to the array size"),
      ),
    ).toBe(true);
  });

  it("should reject an enabled structure field channel in array mode", () => {
    const result = OPCUA.Task.deployReadConfigZ.safeParse({
      ...createConfig([{ field: "Speed" }, { field: "Speed", disabled: true }, {}]),
      sampling: { type: "array", size: 5 },
    });
    expect(result.success).toBe(false);
    expect(result.error?.issues).toEqual([
      expect.objectContaining({
        path: ["channels", 0, "nodeID"],
        message: "Array sampling cannot read structure fields",
      }),
    ]);
  });

  it("should reject a time node in a structure field in array mode", () => {
    const time = { nodeID: "ns=1;s=clock", nodeName: "clock.Now", field: "Now" };
    const array = { type: "array", size: 5 };
    const refused = OPCUA.Task.deployReadConfigZ.safeParse({
      ...createConfig([{}]),
      time,
      sampling: array,
    });
    expect(refused.error?.issues).toEqual([
      expect.objectContaining({
        path: ["time"],
        message: "Array sampling cannot read structure fields",
      }),
    ]);
    const node = OPCUA.Task.deployReadConfigZ.safeParse({
      ...createConfig([{}]),
      time: { ...time, field: "" },
      sampling: array,
    });
    expect(node.success).toBe(true);
    const unary = OPCUA.Task.deployReadConfigZ.safeParse({
      ...createConfig([{}]),
      time,
    });
    expect(unary.success).toBe(true);
  });

  it.each([0, 1.5])("should reject an array size of %d", (size) => {
    const config = {
      ...createConfig([{}]),
      sampling: { type: "array", size },
    };
    const result = OPCUA.Task.deployReadConfigZ.safeParse(config);
    expect(result.success).toBe(false);
    expect(result.error?.issues).toEqual([
      expect.objectContaining({
        path: ["sampling", "size"],
        message: "Array size must be a positive integer",
      }),
    ]);
  });

  it("should require a server before deploy", () => {
    const result = OPCUA.Task.deployReadConfigZ.safeParse({
      ...createConfig([{}]),
      device: undefined,
    });
    expect(result.error?.issues).toContainEqual(
      expect.objectContaining({ path: ["device"], message: "Device is required" }),
    );
  });

  it("should reject a stream rate outside of (0, 10000]", () => {
    const result = OPCUA.Task.deployReadConfigZ.safeParse({
      ...createConfig([{}]),
      streamRate: 20000,
    });
    expect(result.success).toBe(false);
    expect(
      result.error?.issues.some(({ message }) =>
        message.includes("Stream rate must be between 0 and 10000"),
      ),
    ).toBe(true);
  });

  it("should check the stream rate when a node ID warning shows", () => {
    const result = OPCUA.Task.deployReadConfigZ.safeParse({
      ...createConfig([{ nodeID: "ns=1;s=dup" }, { nodeID: "ns=1;s=dup" }]),
      streamRate: 100,
    });
    expect(result.error?.issues).toContainEqual(
      expect.objectContaining({
        path: ["streamRate"],
        message: "Stream rate must be less than or equal to the sample rate",
      }),
    );
  });
});

describe("READ_RATES", () => {
  const savedZ = OPCUA.Task.READ_SCHEMAS.config.check(OPCUA.Task.READ_RATES.check);

  it("should reject a stream rate above the sample rate in unary sampling", () => {
    expect(savedZ.safeParse({ sampleRate: 2, streamRate: 25 }).error?.issues).toEqual([
      expect.objectContaining({ path: ["streamRate"] }),
    ]);
  });

  it("should accept it in array sampling, which has no stream rate", () => {
    const sampling = { type: "array", size: 2 };
    expect(z.validate(savedZ, { sampleRate: 2, streamRate: 25, sampling })).toBe(true);
  });
});

describe("OPC UA Write Task Config Validation", () => {
  const channel = (i: number, extra: object): unknown => ({
    key: `k${i}`,
    nodeID: `ns=1;s=n${i}`,
    nodeName: `n${i}`,
    cmdChannel: 55,
    disabled: false,
    dataType: "float32",
    name: "",
    ...extra,
  });
  const issues = (...channels: unknown[]) =>
    OPCUA.Task.deployWriteConfigZ.safeParse({ device: uuid.create(), channels }).error
      ?.issues;
  const FIX = "Give each its own channel, or switch one off, then deploy the task.";

  it.each([
    { by: "name and ID", extra: {}, nodes: "n0 (ns=1;s=n0) and n1 (ns=1;s=n1)" },
    { by: "ID", extra: { nodeName: "" }, nodes: "ns=1;s=n0 and ns=1;s=n1" },
  ])(
    "should give two nodes on one command channel by their $by",
    ({ extra, nodes }) => {
      const message = `${nodes} both use one channel. ${FIX}`;
      expect(issues(channel(0, extra), channel(1, extra))).toEqual([
        expect.objectContaining({ path: ["channels", 0, "cmdChannel"], message }),
        expect.objectContaining({ path: ["channels", 1, "cmdChannel"], message }),
      ]);
    },
  );

  it("should let a disabled node share a command channel", () => {
    expect(issues(channel(0, {}), channel(1, { disabled: true }))).toBeUndefined();
  });
});

describe("deploy configs", () => {
  it.each([
    ["read", OPCUA.Task.READ_SCHEMAS.config, OPCUA.Task.deployReadConfigZ],
    ["write", OPCUA.Task.WRITE_SCHEMAS.config, OPCUA.Task.deployWriteConfigZ],
  ])("should require an enabled channel to deploy a %s task", (_, draftZ, deployZ) => {
    const issues = deployZ.safeParse(draftZ.parse({})).error?.issues;
    expect(issues).toContainEqual(
      expect.objectContaining({
        path: ["channels"],
        message: "At least one enabled channel is required",
      }),
    );
  });
});
