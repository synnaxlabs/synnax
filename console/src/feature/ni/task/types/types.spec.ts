// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";
import { z } from "zod";

import { NI } from "@/feature/ni";

const DEVICE = "5e1b2f5c-0c3a-4d8e-9f62-3a7d1c4b8e90";

interface ScaleExpectation {
  scale: NI.Task.Scale;
  result: boolean;
}

describe("scales", () => {
  const expectations: ScaleExpectation[] = [
    { scale: NI.Task.createScale("none"), result: true },
    { scale: NI.Task.createScale("linear"), result: true },
    { scale: NI.Task.createScale("map"), result: true },
    { scale: NI.Task.createScale("table"), result: true },
    {
      scale: {
        type: "linear",
        slope: Infinity,
        yIntercept: 0,
        preScaledUnits: "Volts",
        scaledUnits: "Volts",
      },
      result: false,
    },
    {
      scale: {
        type: "linear",
        slope: Infinity,
        yIntercept: 0,
        preScaledUnits: "Volts",
        scaledUnits: "Volts",
      },
      result: false,
    },
    {
      scale: {
        type: "map",
        preScaledUnits: "Volts",
        scaledUnits: "Volts",
        preScaledMin: 2,
        preScaledMax: 1,
        scaledMin: 0,
        scaledMax: 1,
      },
      result: false,
    },
    {
      scale: {
        type: "map",
        preScaledUnits: "Volts",
        scaledUnits: "Volts",
        preScaledMin: 0,
        preScaledMax: 1,
        scaledMin: 1,
        scaledMax: 0,
      },
      result: false,
    },
    {
      scale: {
        type: "table",
        preScaledUnits: "Volts",
        scaledUnits: "Volts",
        preScaledVals: [0, -1],
        scaledVals: [0, 1],
      },
      result: false,
    },
  ];

  expectations.forEach(({ scale, result }) => {
    const { type } = scale;
    it(`should be able to parse ${type} scale`, () => {
      expect(z.validate(NI.Task.SCALE_SCHEMAS[type], scale)).toEqual(result);
    });
  });
});

describe("analog read task", () => {
  it("should be able to parse a valid task", () => {
    expect(
      z.validate(NI.Task.analogReadConfigZ, {
        ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
        streamRate: 1000,
        sampleRate: 2000,
        channels: [{ ...NI.Task.createAIChannel(), key: "0", device: DEVICE }],
      }),
    ).toEqual(true);
  });

  describe("sample rate limits", () => {
    it("should accept sample rate at 1 MHz (max limit)", () => {
      expect(
        z.validate(NI.Task.analogReadConfigZ, {
          ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
          streamRate: 20000,
          sampleRate: 1000000,
          channels: [{ ...NI.Task.createAIChannel(), key: "0", device: DEVICE }],
        }),
      ).toEqual(true);
    });

    it("should reject sample rate exceeding 1 MHz", () => {
      expect(
        z.validate(NI.Task.deployAnalogReadConfigZ, {
          ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
          streamRate: 20000,
          sampleRate: 1000001,
          channels: [{ ...NI.Task.createAIChannel(), key: "0", device: DEVICE }],
        }),
      ).toEqual(false);
    });

    it.each([-1, 65536])("should reject port %i", (port) => {
      expect(
        z.validate(NI.Task.deployAnalogReadConfigZ, {
          ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
          streamRate: 1000,
          sampleRate: 1000,
          channels: [{ ...NI.Task.createAIChannel(), key: "0", device: DEVICE, port }],
        }),
      ).toEqual(false);
    });

    it("should reject negative sample rate", () => {
      expect(
        z.validate(NI.Task.deployAnalogReadConfigZ, {
          ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
          streamRate: 1000,
          sampleRate: -1,
          channels: [{ ...NI.Task.createAIChannel(), key: "0", device: DEVICE }],
        }),
      ).toEqual(false);
    });
  });

  describe("analog write task", () => {
    it("should be able to parse a valid task", () => {
      expect(
        z.validate(NI.Task.analogWriteConfigZ, {
          ...NI.Task.ANALOG_WRITE_SCHEMAS.config.parse({}),
          device: DEVICE,
          channels: [{ ...NI.Task.createAOChannel(), key: "0" }],
        }),
      ).toEqual(true);
    });
  });

  describe("digital read task", () => {
    it("should be able to parse a valid task", () => {
      expect(
        z.validate(NI.Task.digitalReadConfigZ, {
          ...NI.Task.DIGITAL_READ_SCHEMAS.config.parse({}),
          device: DEVICE,
          channels: [{ ...NI.Task.createDIChannel(), key: "0" }],
        }),
      ).toEqual(true);
    });
  });

  describe("digital write task", () => {
    it("should be able to parse a valid task", () => {
      expect(
        z.validate(NI.Task.digitalWriteConfigZ, {
          ...NI.Task.DIGITAL_WRITE_SCHEMAS.config.parse({}),
          device: DEVICE,
          channels: [{ ...NI.Task.createDOChannel(), key: "0" }],
        }),
      ).toEqual(true);
    });
  });

  describe("counter read task", () => {
    it("should be able to parse a valid task", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [{ ...NI.Task.createCIChannel(), key: "0", device: DEVICE }],
        }),
      ).toEqual(true);
    });

    it("should fail to parse a task with sample rate less than stream rate", () => {
      expect(
        z.validate(NI.Task.deployCounterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 1000,
          sampleRate: 500,
          channels: [{ ...NI.Task.createCIChannel(), key: "0", device: DEVICE }],
        }),
      ).toEqual(false);
    });

    it("should be able to parse a task with ci_edge_count channels", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [
            { ...NI.Task.createCIChannel("ci_edge_count"), key: "0", device: DEVICE },
          ],
        }),
      ).toEqual(true);
    });

    it("should be able to parse a task with mixed ci_frequency and ci_edge_count channels", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [
            {
              ...NI.Task.createCIChannel("ci_frequency"),
              key: "0",
              device: DEVICE,
              port: 0,
            },
            {
              ...NI.Task.createCIChannel("ci_edge_count"),
              key: "1",
              device: DEVICE,
              port: 1,
            },
          ],
        }),
      ).toEqual(true);
    });

    it("should be able to parse a task with ci_period channels", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [
            { ...NI.Task.createCIChannel("ci_period"), key: "0", device: DEVICE },
          ],
        }),
      ).toEqual(true);
    });

    it("should be able to parse a task with mixed ci_frequency, ci_edge_count, and ci_period channels", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [
            {
              ...NI.Task.createCIChannel("ci_frequency"),
              key: "0",
              device: DEVICE,
              port: 0,
            },
            {
              ...NI.Task.createCIChannel("ci_edge_count"),
              key: "1",
              device: DEVICE,
              port: 1,
            },
            {
              ...NI.Task.createCIChannel("ci_period"),
              key: "2",
              device: DEVICE,
              port: 2,
            },
          ],
        }),
      ).toEqual(true);
    });

    it("should be able to parse a task with ci_pulse_width channels", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [
            { ...NI.Task.createCIChannel("ci_pulse_width"), key: "0", device: DEVICE },
          ],
        }),
      ).toEqual(true);
    });

    it("should be able to parse a task with ci_semi_period channels", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [
            { ...NI.Task.createCIChannel("ci_semi_period"), key: "0", device: DEVICE },
          ],
        }),
      ).toEqual(true);
    });

    it("should be able to parse a task with ci_two_edge_sep channels", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [
            { ...NI.Task.createCIChannel("ci_two_edge_sep"), key: "0", device: DEVICE },
          ],
        }),
      ).toEqual(true);
    });

    it("should be able to parse a task with all CI channel types", () => {
      expect(
        z.validate(NI.Task.counterReadConfigZ, {
          ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
          streamRate: 25,
          sampleRate: 1000,
          channels: [
            {
              ...NI.Task.createCIChannel("ci_frequency"),
              key: "0",
              device: DEVICE,
              port: 0,
            },
            {
              ...NI.Task.createCIChannel("ci_edge_count"),
              key: "1",
              device: DEVICE,
              port: 1,
            },
            {
              ...NI.Task.createCIChannel("ci_period"),
              key: "2",
              device: DEVICE,
              port: 2,
            },
            {
              ...NI.Task.createCIChannel("ci_pulse_width"),
              key: "3",
              device: DEVICE,
              port: 3,
            },
            {
              ...NI.Task.createCIChannel("ci_semi_period"),
              key: "4",
              device: DEVICE,
              port: 4,
            },
            {
              ...NI.Task.createCIChannel("ci_two_edge_sep"),
              key: "5",
              device: DEVICE,
              port: 5,
            },
          ],
        }),
      ).toEqual(true);
    });

    // NOTE: This test is commented out because the validation for "at least one enabled
    // channel" is handled in the C++ driver code, not in the TypeScript schema.
    // Disabled channels are filtered out during task configuration. This matches the
    // behavior of Analog Read and Digital Read tasks.
    // it("should fail to parse a task with no enabled channels", () => {
    //   expect(
    //     z.validate(NI.Task.counterReadConfigZ, {
    //       ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
    //       streamRate: 25,
    //       sampleRate: 1000,
    //       channels: [
    //         {
    //           ...NI.Task.createCIChannel(),
    //           key: "0",
    //           device: DEVICE,
    //           enabled: false,
    //         },
    //       ],
    //     }),
    //   ).toEqual(false);
    // });
  });
});

describe("draft configs", () => {
  // Drafts persist server-side before configuration, so the shape schema must
  // accept every zero config; retrieve parses with it.
  it("should accept the zero analog read config", () => {
    expect(
      z.validate(
        NI.Task.ANALOG_READ_SCHEMAS.config,
        NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
  it("should accept the zero analog write config", () => {
    expect(
      z.validate(
        NI.Task.ANALOG_WRITE_SCHEMAS.config,
        NI.Task.ANALOG_WRITE_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
  it("should accept the zero counter read config", () => {
    expect(
      z.validate(
        NI.Task.COUNTER_READ_SCHEMAS.config,
        NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
  it("should accept the zero digital read config", () => {
    expect(
      z.validate(
        NI.Task.DIGITAL_READ_SCHEMAS.config,
        NI.Task.DIGITAL_READ_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
  it("should accept the zero digital write config", () => {
    expect(
      z.validate(
        NI.Task.DIGITAL_WRITE_SCHEMAS.config,
        NI.Task.DIGITAL_WRITE_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
});

describe("deploy configs", () => {
  it.each([
    [
      "analog read",
      NI.Task.ANALOG_READ_SCHEMAS.config,
      NI.Task.deployAnalogReadConfigZ,
    ],
    [
      "analog write",
      NI.Task.ANALOG_WRITE_SCHEMAS.config,
      NI.Task.deployAnalogWriteConfigZ,
    ],
    [
      "counter read",
      NI.Task.COUNTER_READ_SCHEMAS.config,
      NI.Task.deployCounterReadConfigZ,
    ],
    [
      "digital read",
      NI.Task.DIGITAL_READ_SCHEMAS.config,
      NI.Task.deployDigitalReadConfigZ,
    ],
    [
      "digital write",
      NI.Task.DIGITAL_WRITE_SCHEMAS.config,
      NI.Task.deployDigitalWriteConfigZ,
    ],
  ])("should require an enabled channel to deploy a %s task", (_, draftZ, deployZ) => {
    const issues = deployZ.safeParse(draftZ.parse({})).error?.issues;
    expect(issues).toContainEqual(
      expect.objectContaining({
        path: ["channels"],
        message: "At least one enabled channel is required",
      }),
    );
  });

  it("should report a channel with no device when no channel is enabled", () => {
    const issues = NI.Task.deployAnalogReadConfigZ
      .safeParse(
        NI.Task.ANALOG_READ_SCHEMAS.config.parse({
          channels: [{ ...NI.Task.createAIChannel(), key: "0", disabled: true }],
        }),
      )
      .error?.issues.map(({ path, message }) => ({ path, message }));
    expect(issues).toEqual([
      { path: ["channels"], message: "At least one enabled channel is required" },
      { path: ["channels", 0, "device"], message: "Device is required" },
    ]);
  });

  it.each([
    [
      "analog write",
      NI.Task.deployAnalogWriteConfigZ,
      { ...NI.Task.createAOChannel(), key: "0" },
    ],
    [
      "digital read",
      NI.Task.deployDigitalReadConfigZ,
      { ...NI.Task.createDIChannel(), key: "0" },
    ],
    [
      "digital write",
      NI.Task.deployDigitalWriteConfigZ,
      { ...NI.Task.createDOChannel(), key: "0" },
    ],
  ])("should require a device on each channel of a %s task", (_, deployZ, ch) => {
    const issues = deployZ.safeParse({ channels: [ch] }).error?.issues;
    expect(issues).toContainEqual(
      expect.objectContaining({
        path: ["channels", 0, "device"],
        message: "Device is required",
      }),
    );
    expect(issues).not.toContainEqual(expect.objectContaining({ path: ["device"] }));
  });

  const RANGE_MESSAGE = "must be less than upper";

  const rangeIssues = (lower: number, upper: number, disabled = false) =>
    NI.Task.deployAnalogReadConfigZ
      .safeParse({
        ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({
          channels: [{ ...NI.Task.createAIChannel(), key: "0", device: DEVICE }],
        }),
        channels: [
          { ...NI.Task.createAIChannel(), key: "0", device: DEVICE },
          {
            ...NI.Task.createAIChannel(),
            key: "1",
            device: DEVICE,
            range: { lower, upper },
            disabled,
          },
        ],
      })
      .error?.issues.filter(({ message }) => message === RANGE_MESSAGE)
      .map(({ path }) => path);

  it.each([
    ["above", 5, -5],
    ["equal to", 5, 5],
  ])("should reject a lower bound %s the upper bound", (_, lower, upper) => {
    expect(rangeIssues(lower, upper)).toEqual([["channels", 1, "range", "lower"]]);
  });

  it("should accept a lower bound below the upper bound", () => {
    expect(rangeIssues(-5, 5) ?? []).toEqual([]);
  });

  it("should reject a reversed range on a disabled channel", () => {
    expect(rangeIssues(5, -5, true)).toEqual([["channels", 1, "range", "lower"]]);
  });

  it.each([
    [
      "analog write",
      NI.Task.deployAnalogWriteConfigZ,
      {
        ...NI.Task.ANALOG_WRITE_SCHEMAS.config.parse({ device: DEVICE, channels: [] }),
        channels: [
          { ...NI.Task.createAOChannel(), key: "0", range: { lower: 1, upper: 0 } },
        ],
      },
    ],
    [
      "counter read",
      NI.Task.deployCounterReadConfigZ,
      {
        ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({ channels: [] }),
        channels: [
          {
            ...NI.Task.createCIChannel(),
            key: "0",
            device: DEVICE,
            range: { lower: 1, upper: 0 },
          },
        ],
      },
    ],
  ])("should reject a reversed range on a %s channel", (_, deployZ, config) => {
    const paths = deployZ
      .safeParse(config)
      .error?.issues.filter(({ message }) => message === RANGE_MESSAGE)
      .map(({ path }) => path);
    expect(paths).toEqual([["channels", 0, "range", "lower"]]);
  });
});

describe("default ranges", () => {
  const hardware = {
    ...ni.device.hardwareZ.parse({}),
    aiCurrentRanges: [
      { lower: -0.01, upper: 0.01 },
      { lower: -0.02, upper: 0.02 },
    ],
    aoCurrentRanges: [{ lower: 0, upper: 0.02 }],
  };
  const current = NI.Task.createAIChannel("ai_current");

  it("should give a current input the widest current range", () => {
    expect(NI.Task.defaultAIRange("ai_voltage", current, hardware)).toEqual({
      lower: -0.02,
      upper: 0.02,
    });
  });

  it("should give a current output the device's current range", () => {
    expect(NI.Task.defaultAORange("ao_current", hardware)).toEqual({
      lower: 0,
      upper: 0.02,
    });
  });

  it("should give a new voltage input the widest voltage range", () => {
    expect(
      NI.Task.defaultAIVoltageRange({
        ...hardware,
        aiVoltageRanges: [
          { lower: -1, upper: 1 },
          { lower: -5, upper: 5 },
        ],
      }),
    ).toEqual({ lower: -5, upper: 5 });
  });

  it("should give a new voltage input ±10 V on a device that reports no ranges", () => {
    expect(NI.Task.defaultAIVoltageRange(hardware)).toEqual({ lower: -10, upper: 10 });
    expect(NI.Task.defaultAIVoltageRange()).toEqual({ lower: -10, upper: 10 });
  });

  it.each([
    "ai_rtd",
    "ai_thermistor_iex",
    "ai_thermistor_vex",
    "ai_thermocouple",
  ] as const)("should give %s a range of 0 to 100 °C", (type) => {
    const channel = NI.Task.createAIChannel(type);
    expect(NI.Task.defaultAIRange("ai_voltage", channel, hardware)).toEqual({
      lower: 0,
      upper: 100,
    });
  });

  it("should give 0 to 100 °C in the units the channel keeps", () => {
    const channel = NI.Task.AI_CHANNEL_SCHEMAS.ai_thermocouple.parse({
      type: "ai_thermocouple",
      units: "Kelvins",
    });
    expect(NI.Task.defaultAIRange("ai_temp_builtin", channel, hardware)).toEqual({
      lower: 273.15,
      upper: 373.15,
    });
  });

  it.each([
    [
      "a voltage input",
      NI.Task.defaultAIRange(
        "ai_current",
        NI.Task.createAIChannel("ai_voltage"),
        hardware,
      ),
    ],
    ["a voltage output", NI.Task.defaultAORange("ao_voltage", hardware)],
    ["a device with no hardware", NI.Task.defaultAIRange("ai_voltage", current)],
    [
      "a temperature input that measured temperature before",
      NI.Task.defaultAIRange(
        "ai_thermocouple",
        NI.Task.createAIChannel("ai_rtd"),
        hardware,
      ),
    ],
  ])("should keep the range of %s", (_, range) => {
    expect(range).toBeUndefined();
  });
});
