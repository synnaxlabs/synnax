// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, status } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Rack } from "@/platform/rack";

const createRack = (
  key: rack.Key,
  integrations: rack.Integration[],
  running: boolean,
) =>
  rack.payloadZ.parse({
    key,
    name: `Rack ${key}`,
    role: uuid.create(),
    integrations,
    status: running
      ? status.create<typeof rack.statusDetailsZ>({
          variant: "success",
          message: "Running",
          details: { running: true },
        })
      : undefined,
  });

const createRackWithStatus = (variant: status.Variant, running: boolean) =>
  rack.payloadZ.parse({
    key: 1,
    name: "Rack 1",
    role: uuid.create(),
    integrations: ["opc"],
    status: status.create<typeof rack.statusDetailsZ>({
      variant,
      message: "Heartbeat",
      details: { running },
    }),
  });

const createStartingRack = (key: rack.Key, integrations: rack.Integration[]) =>
  rack.payloadZ.parse({
    key,
    name: `Rack ${key}`,
    role: uuid.create(),
    integrations,
    status: status.create<typeof rack.statusDetailsZ>({
      variant: "loading",
      message: "Driver is starting",
      description: "The Driver does not take commands yet.",
      details: { running: false },
    }),
  });

describe("isReady", () => {
  it("should return true for a warning from a running Driver", () => {
    expect(Rack.isReady(createRackWithStatus("warning", true))).toBe(true);
  });

  it("should return false for a success without a running Driver", () => {
    expect(Rack.isReady(createRackWithStatus("success", false))).toBe(false);
  });

  it("should return false for an error from a running Driver", () => {
    expect(Rack.isReady(createRackWithStatus("error", true))).toBe(false);
  });
});

describe("isStarting", () => {
  it("should return true only while the status says that the Driver starts", () => {
    expect(Rack.isStarting(createRackWithStatus("loading", false))).toBe(true);
    expect(Rack.isStarting(createRackWithStatus("success", true))).toBe(false);
    expect(Rack.isStarting(createRackWithStatus("warning", false))).toBe(false);
    expect(Rack.isStarting(createRack(1, ["opc"], false))).toBe(false);
  });
});

describe("getDefault", () => {
  it("should return the only ready rack that runs the integration", () => {
    const racks = [createRack(1, ["opc"], true), createRack(2, ["opc"], false)];
    expect(Rack.getDefault(racks, "opc")).toBe(1);
  });

  it("should return undefined when several ready racks run the integration", () => {
    const racks = [createRack(1, ["opc"], true), createRack(2, ["opc"], true)];
    expect(Rack.getDefault(racks, "opc")).toBeUndefined();
  });

  it("should return undefined when no ready rack runs the integration", () => {
    const racks = [createRack(1, ["can"], true)];
    expect(Rack.getDefault(racks, "opc")).toBeUndefined();
  });
});

const OPC = { integration: rack.integrationZ.enum.opc, name: "OPC UA" };
const CAN = { integration: rack.integrationZ.enum.can, name: "CAN" };

describe("getBlockedReason", () => {
  describe("across every rack", () => {
    it("should return null when one running rack has the integration", () => {
      const racks = [createRack(1, [], true), createRack(2, ["opc"], true)];
      expect(Rack.getBlockedReason(racks, OPC)).toBeNull();
    });

    it("should block when the only rack with the integration is not running", () => {
      const racks = [createRack(1, ["opc"], false), createRack(2, [], true)];
      expect(Rack.getBlockedReason(racks, OPC)).toEqual({
        message: "No running Driver has OPC UA enabled",
        description: "Start a Driver with OPC UA enabled.",
      });
    });

    it("should say that the only Driver with the integration is starting", () => {
      const racks = [createStartingRack(1, ["opc"]), createRack(2, [], true)];
      expect(Rack.getBlockedReason(racks, OPC)).toEqual({
        message: "Driver is starting",
        description: "The Driver does not take commands yet.",
      });
    });

    it("should ask for a Driver when the one that starts lacks the integration", () => {
      expect(Rack.getBlockedReason([createStartingRack(1, [])], OPC)).toEqual({
        message: "No running Driver has OPC UA enabled",
        description: "Start a Driver with OPC UA enabled.",
      });
    });
  });

  describe("while the Core is out of reach", () => {
    const UNREACHABLE = { ...OPC, unreachable: true };

    it("should not say that a Driver is not running", () => {
      const racks = [createRack(1, ["opc"], false)];
      for (const args of [UNREACHABLE, { ...UNREACHABLE, rack: 1 }])
        expect(Rack.getBlockedReason(racks, args)).toEqual({
          message: "Driver status unknown",
          description: "The Console cannot reach the Core.",
        });
    });

    it("should not say that a Driver is starting", () => {
      const racks = [createStartingRack(1, ["opc"])];
      for (const args of [UNREACHABLE, { ...UNREACHABLE, rack: 1 }])
        expect(Rack.getBlockedReason(racks, args)?.message).toBe(
          "Driver status unknown",
        );
    });

    it("should still say that no rack has the integration", () => {
      const reason = Rack.getBlockedReason([createRack(1, [], true)], UNREACHABLE);
      expect(reason?.message).toBe("No running Driver has OPC UA enabled");
    });

    it("should not block a rack that last ran the integration", () => {
      const racks = [createRack(1, ["opc"], true)];
      expect(Rack.getBlockedReason(racks, UNREACHABLE)).toBeNull();
    });

    it("should still say that the rack lacks the integration", () => {
      const racks = [createRack(1, [], true)];
      const reason = Rack.getBlockedReason(racks, { ...UNREACHABLE, rack: 1 });
      expect(reason?.message).toBe("Rack 1 does not have OPC UA enabled");
    });
  });

  it("should not block a task that the Core runs itself on a Driver", () => {
    const args = { integration: "link", name: "Linked Core" } as const;
    const racks = [createRackWithStatus("disabled", false)];
    expect(Rack.getBlockedReason(racks, args)).toBeNull();
    expect(Rack.getBlockedReason(racks, { ...args, rack: 1 })).toBeNull();
  });

  describe("for an integration that some platforms cannot run", () => {
    it("should name the platform when no rack runs CAN", () => {
      const racks = [createRack(1, ["opc"], true)];
      expect(Rack.getBlockedReason(racks, CAN)).toEqual({
        message: "No running Driver has CAN enabled",
        description:
          "Only a Driver on Linux or Windows can run CAN. Start a Driver with CAN enabled.",
      });
    });

    it("should name the platform when that rack does not run CAN", () => {
      const racks = [createRack(1, ["opc"], true)];
      expect(Rack.getBlockedReason(racks, { ...CAN, rack: 1 })).toEqual({
        message: "Rack 1 does not have CAN enabled",
        description:
          "Only a Driver on Linux or Windows can run CAN. If Rack 1 runs on Linux or " +
          "Windows, enable CAN in its Driver config, then restart the Driver.",
      });
    });

    it.each<[rack.Integration, string, string]>([
      ["ni", "NI", "A Driver on macOS cannot run NI."],
      ["labjack", "LabJack", "A Driver on NI Linux Real-Time cannot run LabJack."],
      ["modbus", "Modbus", "A Driver on NI Linux Real-Time cannot run Modbus."],
    ])("should name the platform that cannot run %s", (integration, name, sentence) => {
      const racks = [createRack(1, [], true)];
      expect(Rack.getBlockedReason(racks, { integration, name })?.description).toBe(
        `${sentence} Start a Driver with ${name} enabled.`,
      );
    });
  });

  describe("scoped to one rack", () => {
    it("should block when that rack lacks the integration, even if another has it", () => {
      const racks = [createRack(1, [], true), createRack(2, ["opc"], true)];
      expect(Rack.getBlockedReason(racks, { ...OPC, rack: 1 })).toEqual({
        message: "Rack 1 does not have OPC UA enabled",
        description:
          "Enable OPC UA in the Driver config on Rack 1, then restart the Driver.",
      });
    });

    it("should block when that rack is not running", () => {
      const racks = [createRack(1, ["opc"], false), createRack(2, ["opc"], true)];
      expect(Rack.getBlockedReason(racks, { ...OPC, rack: 1 })).toEqual({
        message: "Driver not running",
        description: "Start the Driver on Rack 1.",
      });
    });

    const createDownRack = (
      variant: status.Variant,
      message: string,
      description: string,
    ) =>
      rack.payloadZ.parse({
        key: 1,
        name: "Rack 1",
        role: uuid.create(),
        integrations: ["opc"],
        status: status.create<typeof rack.statusDetailsZ>({
          variant,
          message,
          description,
          details: { running: false },
        }),
      });

    it("should say that the Driver of a rack with a warning is not running", () => {
      const r = createDownRack("warning", "Driver status unknown", "");
      expect(Rack.getBlockedReason([r], { ...OPC, rack: 1 })).toEqual({
        message: "Driver not running",
        description: "Start the Driver on Rack 1.",
      });
    });

    it("should say that the Driver of a rack is starting", () => {
      const racks = [createStartingRack(1, ["opc"])];
      expect(Rack.getBlockedReason(racks, { ...OPC, rack: 1 })).toEqual({
        message: "Driver is starting",
        description: "The Driver does not take commands yet.",
      });
    });

    it("should give the status of a rack on a Core without its Driver", () => {
      const description =
        "The Core runs without its embedded Driver, because it started with " +
        "--no-driver or was built without the Driver.";
      const r = createDownRack("disabled", "Driver disabled", description);
      expect(Rack.getBlockedReason([r], { ...OPC, rack: 1 })).toEqual({
        message: "Driver disabled",
        description,
      });
    });

    it("should name the error of a rack whose Driver reports one", () => {
      const r = rack.payloadZ.parse({
        key: 1,
        name: "Rack 1",
        role: uuid.create(),
        integrations: ["opc"],
        status: status.create<typeof rack.statusDetailsZ>({
          variant: "error",
          message: "Driver 0.59.3 cannot work with Core 0.60.1",
          description: "Update the Driver to 0.60.1.",
          details: { running: true },
        }),
      });
      expect(Rack.getBlockedReason([r], { ...OPC, rack: 1 })).toEqual({
        message: "Driver 0.59.3 cannot work with Core 0.60.1",
        description: "Update the Driver to 0.60.1.",
      });
    });

    it("should return null when that rack runs the integration", () => {
      const racks = [createRack(1, ["opc"], true), createRack(2, [], false)];
      expect(Rack.getBlockedReason(racks, { ...OPC, rack: 1 })).toBeNull();
    });

    it("should block when that rack no longer exists", () => {
      const racks = [createRack(2, ["opc"], true)];
      expect(Rack.getBlockedReason(racks, { ...OPC, rack: 1 })).toEqual({
        message: "This Driver no longer exists",
        description: "Pick another Driver.",
      });
    });
  });
});

describe("getOffReason", () => {
  const messageOf = (running: boolean, args: Partial<Rack.OffReasonArgs> = {}) =>
    Rack.getOffReason([createRack(1, [], running)], { name: "OPC UA", ...args })
      .message;

  it("should say whether a Driver runs while the Core answers", () => {
    expect(messageOf(true)).toBe("Your Driver is running, but OPC UA is off");
    expect(messageOf(false)).toBe("No Driver is running");
  });

  it("should say that a Driver is starting only when no Driver runs", () => {
    const starting = createStartingRack(1, []);
    const args = { name: "OPC UA" };
    expect(Rack.getOffReason([starting], args)).toEqual({
      message: "Driver is starting",
      description: "The Driver does not take commands yet.",
    });
    expect(Rack.getOffReason([starting, createRack(2, [], true)], args).message).toBe(
      "Your Driver is running, but OPC UA is off",
    );
    expect(Rack.getOffReason([starting], { ...args, unreachable: true }).message).toBe(
      "No Driver has OPC UA enabled",
    );
  });

  it("should not say whether a Driver runs while the Core is out of reach", () => {
    for (const running of [true, false])
      expect(messageOf(running, { unreachable: true })).toBe(
        "No Driver has OPC UA enabled",
      );
  });

  it("should name the rack that lacks the integration, even in an outage", () => {
    for (const unreachable of [true, false])
      expect(messageOf(true, { rack: 1, unreachable })).toBe(
        "Rack 1 does not have OPC UA enabled",
      );
  });
});
