// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { labjack } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { LabJack } from "@/feature/labjack";

const typed = (identifier: string, model: labjack.device.Model) =>
  labjack.device.deviceZ.parse({
    rack: 7,
    name: "Bench T7",
    serial: 470010001,
    connection: "LJM_ctUSB",
    identifier,
    model,
    ports: { model },
  });

describe("LabJack.Device.fromTyped", () => {
  it("should map the typed model to the task model", () => {
    expect(LabJack.Device.fromTyped(typed("bench", "t4")).model).toBe(
      LabJack.Device.T4_MODEL,
    );
    expect(LabJack.Device.fromTyped(typed("bench", "t7")).model).toBe(
      LabJack.Device.T7_MODEL,
    );
    expect(LabJack.Device.fromTyped(typed("bench", "t8")).model).toBe(
      LabJack.Device.T8_MODEL,
    );
  });

  it("should carry the key, rack, name, and identifier", () => {
    const dev = typed("bench", "t7");
    expect(LabJack.Device.fromTyped(dev)).toEqual({
      key: dev.key,
      rack: 7,
      name: "Bench T7",
      model: LabJack.Device.T7_MODEL,
      identifier: "bench",
      configured: true,
    });
  });

  it("should mark a device without an identifier as not configured", () => {
    expect(LabJack.Device.fromTyped(typed("", "t7")).configured).toBe(false);
  });
});

describe("LabJack.Device.toView", () => {
  it("should read the identifier from the generic properties", () => {
    expect(
      LabJack.Device.toView({
        key: "470010001",
        rack: 7,
        name: "Bench T7",
        make: LabJack.Device.MAKE,
        model: LabJack.Device.T7_MODEL,
        location: "LJM_ctUSB",
        configured: true,
        properties: { ...LabJack.Device.ZERO_PROPERTIES, identifier: "bench" },
      }),
    ).toEqual({
      key: "470010001",
      rack: 7,
      name: "Bench T7",
      model: LabJack.Device.T7_MODEL,
      identifier: "bench",
      configured: true,
    });
  });
});
