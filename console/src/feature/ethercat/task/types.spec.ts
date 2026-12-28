// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { EtherCAT } from "@/feature/ethercat";
import {
  createCalibratedDescription,
  createDewesoftXSettings,
  createRepeatedNamePDOs,
  createUnresolvedReadChannel,
  createUnresolvedWriteChannel,
  STATUS_ENTRY,
  STRAIN_ENTRY,
  STRAIN_SAMPLE_ENTRY,
} from "@/feature/ethercat/testutil";

const DEV = "2b3c4d5e-6f70-4182-9a3b-4c5d6e7f8091";
const FIRST = "3c4d5e6f-7081-4293-8b4c-5d6e7f809102";
const LAST = "4d5e6f70-8192-43a4-9c5d-6e7f80910213";

describe("usableEntries", () => {
  const props = (
    inputs: ethercat.slave.InputEntry[],
    settings?: ethercat.slave.Settings,
  ): Pick<ethercat.slave.Slave, "pdos" | "settings"> => ({
    pdos: { inputs, outputs: [] },
    settings,
  });

  it("should list an address that two PDOs map only once", () => {
    const value = { ...STATUS_ENTRY, name: "Value", pdoName: "Channel 1" };
    const entries = EtherCAT.Task.usableEntries(
      props([value, { ...value, pdoName: "Other" }]),
      "inputs",
    );
    expect(entries).toEqual([value]);
  });

  it("should keep entries that share a name but not an address", () => {
    const { inputs } = createRepeatedNamePDOs();
    expect(EtherCAT.Task.usableEntries(props(inputs), "inputs")).toHaveLength(8);
  });

  it("should leave out the inputs that only another program reads", () => {
    const entries = EtherCAT.Task.usableEntries(
      props([STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY], createDewesoftXSettings(true)),
      "inputs",
    );
    expect(entries).toEqual([STRAIN_ENTRY]);
  });
});

describe("isCalibrated", () => {
  const props = (
    entry: ethercat.slave.InputEntry,
  ): Pick<ethercat.slave.Slave, "pdos" | "settings"> => ({
    pdos: { inputs: [entry], outputs: [] },
    settings: createCalibratedDescription(),
  });

  it("should calibrate an entry that sends integers", () => {
    expect(EtherCAT.Task.isCalibrated(props(STRAIN_ENTRY), STRAIN_ENTRY)).toBe(true);
  });

  it("should not calibrate an entry that sends floats, as newer firmware does", () => {
    const float = { ...STRAIN_ENTRY, dataType: "float32" };
    expect(EtherCAT.Task.isCalibrated(props(float), float)).toBe(false);
  });

  it("should not calibrate an entry that the catalog does not calibrate", () => {
    expect(
      EtherCAT.Task.isCalibrated(props(STRAIN_SAMPLE_ENTRY), STRAIN_SAMPLE_ENTRY),
    ).toBe(false);
  });
});

describe("getEntryLabel", () => {
  it("should prefix the entry name with its PDO name", () => {
    const { inputs } = createRepeatedNamePDOs();
    expect(EtherCAT.Task.getEntryLabel(inputs[1])).toBe("Channel 2 › Input");
  });

  it("should use the entry name alone when the PDO name is unknown", () => {
    expect(EtherCAT.Task.getEntryLabel(STATUS_ENTRY)).toBe("Status");
  });

  it("should use the entry name alone when the PDO name is empty", () => {
    expect(EtherCAT.Task.getEntryLabel({ ...STATUS_ENTRY, pdoName: "" })).toBe(
      "Status",
    );
  });
});

describe("entryAt", () => {
  it("should return the entry at the address", () => {
    const { inputs } = createRepeatedNamePDOs();
    expect(EtherCAT.Task.entryAt(inputs, { index: 0x6020, subIndex: 1 })).toBe(
      inputs[2],
    );
  });

  it("should return undefined when the slave has no entry at the address", () => {
    const { inputs } = createRepeatedNamePDOs();
    expect(
      EtherCAT.Task.entryAt(inputs, { index: 0x6020, subIndex: 2 }),
    ).toBeUndefined();
  });
});

describe("getUnresolvedMessage", () => {
  const slave = { name: "EL1008", pdos: createRepeatedNamePDOs() };

  it("should say when no entry on the slave carries the name", () => {
    expect(EtherCAT.Task.getUnresolvedMessage("Velocity", slave, "inputs")).toBe(
      "'Velocity' matches no input entry on module EL1008. Pick an entry.",
    );
  });

  it("should name the one entry that carries the name", () => {
    const value = { ...STATUS_ENTRY, name: "Value", pdoName: "Channel 1" };
    const single = {
      ...slave,
      pdos: { inputs: [value, { ...value, pdoName: "Compact" }], outputs: [] },
    };
    expect(EtherCAT.Task.getUnresolvedMessage("Value", single, "inputs")).toBe(
      "'Value' matches input entry 0x6000:01 (Channel 1) on module EL1008. " +
        "Pick an entry.",
    );
  });

  it("should list every address that carries the name", () => {
    const outputs = createRepeatedNamePDOs().outputs.slice(0, 2);
    const two = { ...slave, pdos: { inputs: [], outputs } };
    expect(EtherCAT.Task.getUnresolvedMessage("Output", two, "outputs")).toBe(
      "'Output' matches more than one output entry on module EL1008: " +
        "0x7000:01 (Channel 1), 0x7010:01 (Channel 2). Pick an entry.",
    );
  });
});

describe("default channel names", () => {
  const nameOf = (inputs: ethercat.slave.InputEntry[], entry: ethercat.PDOEntry) =>
    EtherCAT.Task.readChannelName(
      ethercat.slave.slaveZ.parse({
        rack: 1,
        name: "EL1008",
        identifier: "dev",
        vendorId: 2,
        productCode: 1,
        revision: 1,
        master: FIRST,
        pdos: { inputs, outputs: [] },
      }),
      EtherCAT.Task.createEntryReadChannel(DEV, entry),
      new Map(),
    );

  it("should use the entry name when it is unique on the slave", () => {
    expect(nameOf([STATUS_ENTRY], STATUS_ENTRY)).toBe("dev_Status");
  });

  it("should add the PDO name when the entry name repeats", () => {
    const { inputs } = createRepeatedNamePDOs();
    expect(nameOf(inputs, inputs[2])).toBe("dev_Channel_3_Input");
  });

  it("should give each of eight repeated entries a different name", () => {
    const { inputs } = createRepeatedNamePDOs();
    expect(new Set(inputs.map((e) => nameOf(inputs, e))).size).toBe(8);
  });

  it("should add the address when the entry name repeats and no PDO name is known", () => {
    const inputs = createRepeatedNamePDOs().inputs.map(({ pdoName: _, ...e }) => e);
    expect(nameOf(inputs, inputs[1])).toBe("dev_Input_6010_01");
  });

  it("should throw when the slave has no entry at the address", () => {
    expect(() => nameOf([STATUS_ENTRY], { ...STATUS_ENTRY, subIndex: 2 })).toThrow(
      "The module has no entry at 0x6000:02",
    );
  });
});

describe("hasEntry", () => {
  it("should not count an entry channel with no data type as picked", () => {
    const ch = { ...EtherCAT.Task.createReadChannel([]), index: 0x6000, subIndex: 1 };
    expect(EtherCAT.Task.hasEntry(ch)).toBe(false);
  });

  it("should count an entry channel with an address and a data type as picked", () => {
    const ch = {
      ...EtherCAT.Task.createReadChannel([]),
      index: 0x6000,
      subIndex: 1,
      dataType: "int16",
    };
    expect(EtherCAT.Task.hasEntry(ch)).toBe(true);
  });
});

describe("createReadChannel", () => {
  it("should start with no entry picked when the list is empty", () => {
    const ch = EtherCAT.Task.createReadChannel([]);
    expect(ch.type).toBe("entry");
    expect(EtherCAT.Task.hasEntry(ch)).toBe(false);
    expect(ch.key).not.toBe("");
  });

  it("should copy the slave of the last channel but reset its entry and binding", () => {
    const last = {
      ...EtherCAT.Task.createEntryReadChannel(DEV, STATUS_ENTRY),
      channel: 42,
      raw: { channel: 43 },
      name: "copied",
    };
    const ch = EtherCAT.Task.createReadChannel([last]);
    expect(ch).toMatchObject({
      type: "entry",
      device: DEV,
      channel: 0,
      raw: { channel: 0 },
      name: "",
      index: 0,
      subIndex: 0,
    });
    expect(ch).toHaveProperty("dataType", undefined);
    expect(ch.key).not.toBe(last.key);
  });

  it("should copy the slave of the given channel, not the last one", () => {
    const first = EtherCAT.Task.createEntryReadChannel(FIRST, STATUS_ENTRY);
    const last = EtherCAT.Task.createEntryReadChannel(LAST, STATUS_ENTRY);
    const ch = EtherCAT.Task.createReadChannel([first, last], first.key);
    expect(ch.device).toBe(FIRST);
    expect(EtherCAT.Task.hasEntry(ch)).toBe(false);
  });

  it("should copy the slave of an unresolved channel without its name", () => {
    const ch = EtherCAT.Task.createReadChannel([
      createUnresolvedReadChannel(DEV, "Input"),
    ]);
    expect(ch.type).toBe("entry");
    expect(ch.device).toBe(DEV);
    expect("pdo" in ch).toBe(false);
  });
});

describe("createWriteChannel", () => {
  it("should start with no entry picked when the list is empty", () => {
    const ch = EtherCAT.Task.createWriteChannel([]);
    expect(ch.type).toBe("entry");
    expect(EtherCAT.Task.hasEntry(ch)).toBe(false);
  });

  it("should copy the last channel but reset names, bindings, the entry, and the stop value", () => {
    const last = {
      ...EtherCAT.Task.createEntryWriteChannel(DEV, STATUS_ENTRY),
      cmdChannel: 5,
      stateChannel: 6,
      cmdChannelName: "cmd",
      stateChannelName: "state",
      name: "copied",
      stopValue: 1,
    };
    const ch = EtherCAT.Task.createWriteChannel([last]);
    expect(ch).toMatchObject({
      device: DEV,
      cmdChannel: 0,
      stateChannel: 0,
      cmdChannelName: "",
      stateChannelName: "",
      name: "",
      index: 0,
      stopValue: 0,
    });
    expect(ch.key).not.toBe(last.key);
  });

  it("should copy the slave of the given channel, not the last one", () => {
    const first = EtherCAT.Task.createEntryWriteChannel(FIRST, STATUS_ENTRY);
    const last = EtherCAT.Task.createEntryWriteChannel(LAST, STATUS_ENTRY);
    const ch = EtherCAT.Task.createWriteChannel([first, last], first.key);
    expect(ch.device).toBe(FIRST);
    expect(EtherCAT.Task.hasEntry(ch)).toBe(false);
  });

  it("should copy the slave of an unresolved channel without its name", () => {
    const ch = EtherCAT.Task.createWriteChannel([
      createUnresolvedWriteChannel(DEV, "Output", { cmdChannel: 5 }),
    ]);
    expect(ch).toMatchObject({ type: "entry", device: DEV, cmdChannel: 0, index: 0 });
    expect("pdo" in ch).toBe(false);
  });
});

describe("getPortLabel", () => {
  it("should label a channel with the address of its entry", () => {
    const ch = EtherCAT.Task.createEntryReadChannel(DEV, {
      ...STATUS_ENTRY,
      index: 0x6010,
    });
    expect(EtherCAT.Task.getPortLabel(ch)).toBe("0x6010:01");
  });

  it("should label a channel with no entry as No entry", () => {
    expect(EtherCAT.Task.getPortLabel(EtherCAT.Task.createReadChannel([]))).toBe(
      "No entry",
    );
  });

  it("should label an unresolved channel with its entry name", () => {
    expect(EtherCAT.Task.getPortLabel(createUnresolvedReadChannel(DEV, "Input"))).toBe(
      "Input",
    );
  });
});

describe("EtherCAT Task statusData", () => {
  describe("readStatusDataZ", () => {
    it("should accept null", () => {
      expect(z.validate(EtherCAT.Task.READ_SCHEMAS.statusData, null)).toBe(true);
    });
    it("should accept undefined", () => {
      expect(z.validate(EtherCAT.Task.READ_SCHEMAS.statusData, undefined)).toBe(true);
    });
    it("should accept field errors", () => {
      const result = EtherCAT.Task.READ_SCHEMAS.statusData.safeParse({
        errors: [{ message: "err", path: "/dev" }],
      });
      expect(result.success).toBe(true);
    });
  });

  describe("writeStatusDataZ", () => {
    it("should accept null", () => {
      expect(z.validate(EtherCAT.Task.WRITE_SCHEMAS.statusData, null)).toBe(true);
    });
    it("should accept undefined", () => {
      expect(z.validate(EtherCAT.Task.WRITE_SCHEMAS.statusData, undefined)).toBe(true);
    });
    it("should accept field errors", () => {
      const result = EtherCAT.Task.WRITE_SCHEMAS.statusData.safeParse({
        errors: [{ message: "err", path: "/dev" }],
      });
      expect(result.success).toBe(true);
    });
  });
});

describe("draft configs", () => {
  // Drafts persist server-side before configuration, so the shape schema must
  // accept every zero config; retrieve parses with it.
  it("should accept the zero read config", () => {
    expect(
      z.validate(
        EtherCAT.Task.READ_SCHEMAS.config,
        EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
  it("should accept the zero write config", () => {
    expect(
      z.validate(
        EtherCAT.Task.WRITE_SCHEMAS.config,
        EtherCAT.Task.WRITE_SCHEMAS.config.parse({}),
      ),
    ).toBe(true);
  });
});

describe("legacy shapes", () => {
  it("should reject a legacy manual channel, which the Core migrates first", () => {
    const v0Config = {
      sampleRate: 1000,
      streamRate: 25,
      channels: [
        {
          key: "1",
          type: "manual",
          device: DEV,
          index: 0x6000,
          subindex: 5,
          bitLength: 16,
          dataType: "uint16",
        },
      ],
    };
    expect(EtherCAT.Task.READ_SCHEMAS.config.safeParse(v0Config).success).toBe(false);
  });
});

describe("deploy configs", () => {
  it.each([
    ["read", EtherCAT.Task.READ_SCHEMAS.config, EtherCAT.Task.deployReadConfigZ],
    ["write", EtherCAT.Task.WRITE_SCHEMAS.config, EtherCAT.Task.deployWriteConfigZ],
  ])("should require an enabled channel to deploy a %s task", (_, draftZ, deployZ) => {
    const issues = deployZ.safeParse(draftZ.parse({})).error?.issues;
    expect(issues).toContainEqual(
      expect.objectContaining({
        path: ["channels"],
        message: "At least one enabled channel is required",
      }),
    );
  });

  const issuesOf = (channels: EtherCAT.Task.ReadChannel[]) =>
    EtherCAT.Task.deployReadConfigZ
      .safeParse(EtherCAT.Task.READ_SCHEMAS.config.parse({ channels }))
      .error?.issues.map(({ path, message }) => ({ path, message }));

  it("should ask an enabled channel with no entry for an entry", () => {
    const empty = { ...EtherCAT.Task.createReadChannel([]), device: DEV };
    expect(issuesOf([empty])).toEqual([
      { path: ["channels", 0], message: "Entry is required" },
    ]);
  });

  it("should not ask a disabled channel for an entry", () => {
    const valid = EtherCAT.Task.createEntryReadChannel(DEV, STATUS_ENTRY);
    const empty = { ...EtherCAT.Task.createReadChannel([]), device: DEV };
    expect(issuesOf([valid, { ...empty, disabled: true }])).toBeUndefined();
  });

  it("should ask a channel with no device only for a device", () => {
    expect(issuesOf([EtherCAT.Task.createReadChannel([])])).toEqual([
      { path: ["channels", 0, "device"], message: "Device is required" },
    ]);
  });

  it("should report a missing entry when another channel has no device", () => {
    const empty = { ...EtherCAT.Task.createReadChannel([]), device: DEV };
    expect(issuesOf([empty, EtherCAT.Task.createReadChannel([])])).toEqual([
      { path: ["channels", 1, "device"], message: "Device is required" },
      { path: ["channels", 0], message: "Entry is required" },
    ]);
  });

  it("should leave an unresolved channel to the checks of its slave", () => {
    expect(issuesOf([createUnresolvedReadChannel(DEV, "Input")])).toBeUndefined();
  });
});

describe("slavesOf", () => {
  it("should return each slave of the channels once", () => {
    const channels = [{ device: FIRST }, { device: LAST }, { device: FIRST }];
    expect(EtherCAT.Task.slavesOf({ channels })).toEqual([FIRST, LAST]);
  });

  it("should keep the slaves of a config with a channel that has no slave", () => {
    const channels = [{ device: FIRST }, {}, { device: "" }];
    expect(EtherCAT.Task.slavesOf({ channels })).toEqual([FIRST]);
  });

  it("should return no slaves for a config without channels", () => {
    expect(EtherCAT.Task.slavesOf({})).toEqual([]);
  });
});
