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
          scale: "6f1f5a5e-3c0b-4d5e-9a55-6f4f4a2f7c11",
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
});
