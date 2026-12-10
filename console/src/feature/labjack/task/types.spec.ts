// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { LabJack } from "@/feature/labjack";

const DEVICE = "0b6b6c1e-5f8a-4d7e-9a43-2c1f7e0d9b52";

describe("readStatusDataZ", () => {
  it("should accept null", () => {
    expect(z.validate(LabJack.Task.READ_SCHEMAS.statusData, null)).toBe(true);
  });
  it("should accept undefined", () => {
    expect(z.validate(LabJack.Task.READ_SCHEMAS.statusData, undefined)).toBe(true);
  });
  it("should accept a valid errors object", () => {
    const result = LabJack.Task.READ_SCHEMAS.statusData.safeParse({
      errors: [{ message: "bad", path: "/dev/ai0" }],
    });
    expect(result.success).toBe(true);
  });
});

describe("readConfigZ", () => {
  const readConfigZ = LabJack.Task.READ_SCHEMAS.config;
  const deployReadConfigZ = LabJack.Task.deployReadConfigZ;
  it("should validate a valid read configuration", () => {
    const validConfig = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          channel: 1,
          disabled: false,
          type: "analog",
          name: "Test_AI_Channel",
          port: "AIN0",
          scale: { type: "none" },
          range: 10,
        },
        {
          key: "2",
          channel: 2,
          disabled: false,
          type: "digital",
          name: "Test_DI_Channel",
          port: "DIO0",
        },
      ],
      sampleRate: 1000,
      streamRate: 500,
    };

    const result = readConfigZ.safeParse(validConfig);
    expect(result.success).toBe(true);
    expect(result.data?.channels).toHaveLength(2);
  });

  it("should mint a UUID key when the configuration lacks one", () => {
    const result = readConfigZ.safeParse({ device: DEVICE });
    expect(result.success).toBe(true);
    expect(result.data?.key).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/,
    );
  });

  it("should reject a configuration with sampleRate exceeding the maximum", () => {
    const configWithInvalidSampleRate = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          channel: 1,
          disabled: false,
          type: "analog",
          name: "Test_AI_Channel",
          port: "AIN0",
          scale: { type: "none" },
          range: 10,
        },
      ],
      sampleRate: 60000, // Exceeds the max of 50000
      streamRate: 500,
    };

    const result = deployReadConfigZ.safeParse(configWithInvalidSampleRate);
    expect(result.success).toBe(false);
    if (!result.success) {
      expect(result.error.issues.length).toBeGreaterThan(0);
      expect(result.error.issues[0].path).toContain("sampleRate");
    }
  });

  it("should reject a configuration with streamRate exceeding the maximum", () => {
    const configWithInvalidStreamRate = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          channel: 1,
          disabled: false,
          type: "analog",
          name: "Test_AI_Channel",
          port: "AIN0",
          scale: { type: "none" },
          range: 10,
        },
      ],
      sampleRate: 1000,
      streamRate: 60000, // Exceeds the max of 50000
    };

    const result = deployReadConfigZ.safeParse(configWithInvalidStreamRate);
    expect(result.success).toBe(false);
    if (!result.success) {
      expect(result.error.issues.length).toBeGreaterThan(0);
      expect(result.error.issues[0].path).toContain("streamRate");
    }
  });

  it("should reject a configuration with invalid stream rate refinement", () => {
    const configWithInvalidStreamRateRefinement = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          channel: 1,
          disabled: false,
          type: "analog",
          name: "Test_AI_Channel",
          port: "AIN0",
          scale: { type: "none" },
          range: 10,
        },
      ],
      sampleRate: 100,
      streamRate: 200, // streamRate > sampleRate will violate the refinement
    };

    expect(deployReadConfigZ.validate(configWithInvalidStreamRateRefinement)).toBe(
      false,
    );
  });

  it("should validate a configuration with linear scale", () => {
    const configWithLinearScale = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          channel: 1,
          disabled: false,
          type: "analog",
          name: "ai_with_scale",
          port: "AIN0",
          scale: { type: "linear", slope: 2.5, offset: 0.5 },
          range: 10,
        },
      ],
      sampleRate: 1000,
      streamRate: 500,
    };

    expect(readConfigZ.validate(configWithLinearScale)).toBe(true);
  });

  it("should validate a configuration with map scale", () => {
    const configWithMapScale = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          channel: 1,
          disabled: false,
          type: "analog",
          name: "ai_with_map_scale",
          port: "AIN0",
          scale: {
            type: "map",
            preScaledMin: 0,
            preScaledMax: 10,
            scaledMin: 0,
            scaledMax: 100,
          },
          range: 10,
        },
      ],
      sampleRate: 1000,
      streamRate: 500,
    };

    expect(readConfigZ.validate(configWithMapScale)).toBe(true);
  });
});

describe("writeConfigZ", () => {
  const writeConfigZ = LabJack.Task.WRITE_SCHEMAS.config;
  const deployWriteConfigZ = LabJack.Task.deployWriteConfigZ;
  // Deploy validates form values, which are always shape-parsed first.
  const deployParse = (config: unknown) =>
    deployWriteConfigZ.safeParse(writeConfigZ.parse(config));
  it("should validate a valid write configuration", () => {
    const validConfig = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          disabled: false,
          type: "analog",
          cmdChannelName: "Test_AO_Channel",
          stateChannelName: "",
          port: "DAC0",
          cmdChannel: 1,
          stateChannel: 2,
        },
        {
          key: "2",
          disabled: false,
          type: "digital",
          cmdChannelName: "Test_DO_Channel",
          stateChannelName: "",
          port: "DIO0",
          cmdChannel: 3,
          stateChannel: 4,
        },
      ],
      stateRate: 1000,
    };

    expect(writeConfigZ.validate(validConfig)).toBe(true);
  });

  it("should reject a configuration with duplicate command channels", () => {
    const configWithDuplicateCmdChannels = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          disabled: false,
          type: "analog",
          port: "DAC0",
          cmdChannel: 1,
          stateChannel: 2,
        },
        {
          key: "2",
          disabled: false,
          type: "digital",
          port: "DIO0",
          cmdChannel: 1, // Duplicate command channel
          stateChannel: 3,
        },
      ],
      stateRate: 1000,
    };

    const result = deployParse(configWithDuplicateCmdChannels);
    expect(result.success).toBe(false);
    if (!result.success) {
      expect(result.error.issues.length).toBeGreaterThan(0);
      expect(result.error.issues[0].message).toContain("used for multiple channels");
    }
  });

  it("should reject a configuration with duplicate state channels", () => {
    const configWithDuplicateStateChannels = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          disabled: false,
          type: "analog",
          port: "DAC0",
          cmdChannel: 1,
          stateChannel: 2,
        },
        {
          key: "2",
          disabled: false,
          type: "digital",
          port: "DIO0",
          cmdChannel: 3,
          stateChannel: 2, // Duplicate state channel
        },
      ],
      stateRate: 1000,
    };

    const result = deployParse(configWithDuplicateStateChannels);
    expect(result.success).toBe(false);
    if (!result.success) {
      expect(result.error.issues.length).toBeGreaterThan(0);
      expect(result.error.issues[0].message).toContain("used for multiple channels");
    }
  });

  it("should reject a configuration with stateRate exceeding the maximum", () => {
    const configWithInvalidStateRate = {
      device: DEVICE,
      channels: [
        {
          key: "1",
          disabled: false,
          type: "analog",
          port: "DAC0",
          cmdChannel: 1,
          stateChannel: 2,
        },
      ],
      stateRate: 60000, // Exceeds the max of 50000
    };

    const result = deployParse(configWithInvalidStateRate);
    expect(result.success).toBe(false);
    if (!result.success) {
      expect(result.error.issues.length).toBeGreaterThan(0);
      expect(result.error.issues[0].path).toContain("stateRate");
    }
  });

  it("should not migrate legacy v0 cmdKey shapes", () => {
    // The Core migrates stored configs; the Console only speaks generated shapes, so
    // legacy cmdKey/stateKey fields are stripped rather than translated.
    const v0Config = {
      device: DEVICE,
      stateRate: 1000,
      channels: [
        {
          key: "1",
          enabled: true,
          type: "analog",
          port: "DAC0",
          cmdKey: 1,
          stateKey: 2,
        },
      ],
    };

    const result = writeConfigZ.safeParse(v0Config);
    expect(result.success).toBe(true);
    const [ch] = result.data?.channels as LabJack.Task.WriteChannel[];
    expect(ch.cmdChannel).toBe(0);
    expect(ch.stateChannel).toBe(0);
    expect(ch).not.toHaveProperty("cmdKey");
    expect(ch).not.toHaveProperty("stateKey");
    expect(ch).not.toHaveProperty("enabled");
  });
});

describe("draft configs", () => {
  // Drafts persist server-side before configuration, so the shape schema must
  // accept every zero config; retrieve parses with it.
  it("should accept the zero read config", () => {
    expect(
      z.validate(
        LabJack.Task.READ_SCHEMAS.config,
        LabJack.Task.READ_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
  it("should accept the zero write config", () => {
    expect(
      z.validate(
        LabJack.Task.WRITE_SCHEMAS.config,
        LabJack.Task.WRITE_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
});

describe("deploy configs", () => {
  it.each([
    ["read", LabJack.Task.READ_SCHEMAS.config, LabJack.Task.deployReadConfigZ],
    ["write", LabJack.Task.WRITE_SCHEMAS.config, LabJack.Task.deployWriteConfigZ],
  ])("should require an enabled channel to deploy a %s task", (_, draftZ, deployZ) => {
    const issues = deployZ.safeParse(draftZ.parse({})).error?.issues;
    expect(issues).toContainEqual(
      expect.objectContaining({
        path: ["channels"],
        message: "At least one enabled channel is required",
      }),
    );
  });

  it.each([
    ["read", LabJack.Task.READ_SCHEMAS.config, LabJack.Task.deployReadConfigZ],
    ["write", LabJack.Task.WRITE_SCHEMAS.config, LabJack.Task.deployWriteConfigZ],
  ])("should require a device to deploy a %s task", (_, draftZ, deployZ) => {
    const issues = deployZ.safeParse({ ...draftZ.parse({}), device: "" }).error?.issues;
    expect(issues).toContainEqual(
      expect.objectContaining({ path: ["device"], message: "Device is required" }),
    );
  });

  it.each([
    ["read", LabJack.Task.READ_SCHEMAS.config, LabJack.Task.deployReadConfigZ],
    ["write", LabJack.Task.WRITE_SCHEMAS.config, LabJack.Task.deployWriteConfigZ],
  ])("should refuse a generic device key in a %s task", (_, draftZ, deployZ) => {
    const issues = deployZ.safeParse({ ...draftZ.parse({}), device: "470010001" }).error
      ?.issues;
    expect(issues?.some(({ path }) => path[0] === "device")).toBe(true);
  });
});

describe("deploy negative channels", () => {
  const deploy = (port: string, negChan?: number) =>
    LabJack.Task.deployReadConfigZ.safeParse({
      device: DEVICE,
      sampleRate: 10,
      streamRate: 5,
      channels: [
        {
          ...LabJack.Task.createReadChannel("analog"),
          key: "1",
          channel: 1,
          port,
          negChan,
        },
      ],
    });

  it("should accept a port that reads against ground", () => {
    expect(deploy("AIN3").success).toBe(true);
  });

  it("should accept a port against its pair", () => {
    expect(deploy("AIN2", 3).success).toBe(true);
  });

  it("should refuse a negative channel above AIN127", () => {
    expect(deploy("AIN2", 199).success).toBe(false);
  });

  it("should name the pair of a port that reads differentially", () => {
    expect(deploy("AIN2", 5).error?.issues).toContainEqual(
      expect.objectContaining({
        path: ["channels", 0, "negChan"],
        message: "Negative channel must be ground or AIN3",
      }),
    );
  });

  it("should refuse a differential reading on a port with no pair", () => {
    expect(deploy("AIN3", 4).error?.issues).toContainEqual(
      expect.objectContaining({
        path: ["channels", 0, "negChan"],
        message: "AIN3 can only read against ground",
      }),
    );
  });
});
