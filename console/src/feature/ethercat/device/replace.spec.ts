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

import { EtherCAT } from "@/feature/ethercat";

const MASTER = "5b1e0f4c-7a1d-4c51-9a83-2f0e6d1c3b01";

const createSlave = (
  name: string,
  overrides: Partial<ethercat.slave.Slave>,
  { configured = true, connected = false } = {},
): ethercat.slave.Slave =>
  ethercat.slave.slaveZ.parse({
    name,
    rack: 1,
    master: MASTER,
    vendorId: 0xdead,
    productCode: 7,
    revision: 1,
    identifier: configured ? name.slice(0, 12) : "",
    status: {
      key: name,
      name,
      variant: "info",
      message: "",
      time: 0,
      details: { rack: 1, slave: "5b1e0f4c-7a1d-4c51-9a83-2f0e6d1c3b02", connected },
    },
    ...overrides,
  });

const NEW = { configured: false, connected: true };

const namesOf = (replacements: EtherCAT.Device.Replacement[]) =>
  replacements.map(({ slave, old }) => [slave.name, old.map((o) => o.name)]);

describe("findReplacements", () => {
  it("should pair a new slave with an old slave of its model on its master", () => {
    const slaves = [
      createSlave("old", { serial: 0 }),
      createSlave("new", { serial: 77, revision: 2 }, NEW),
    ];
    expect(namesOf(EtherCAT.Device.findReplacements(slaves))).toEqual([
      ["new", ["old"]],
    ]);
  });

  it("should give the old slaves in order of name", () => {
    const slaves = [
      createSlave("third", {}),
      createSlave("first", {}),
      createSlave("new", {}, NEW),
    ];
    expect(namesOf(EtherCAT.Device.findReplacements(slaves))).toEqual([
      ["new", ["first", "third"]],
    ]);
  });

  it("should not pair slaves of another product, vendor, master, or rack", () => {
    const slaves = [
      createSlave("product", { productCode: 8 }),
      createSlave("vendor", { vendorId: 0xbeef }),
      createSlave("master", { master: "5b1e0f4c-7a1d-4c51-9a83-2f0e6d1c3b03" }),
      createSlave("rack", { rack: 2 }),
      createSlave("new", {}, NEW),
    ];
    expect(EtherCAT.Device.findReplacements(slaves)).toEqual([]);
  });

  it("should not pair an old slave that is connected, disabled, or not configured", () => {
    const slaves = [
      createSlave("connected", {}, { connected: true }),
      createSlave("disabled", { disabled: true }),
      createSlave("unconfigured", {}, { configured: false }),
      createSlave("new", {}, NEW),
    ];
    expect(EtherCAT.Device.findReplacements(slaves)).toEqual([]);
  });

  it("should not pair a new slave that is disconnected", () => {
    const slaves = [
      createSlave("old", {}),
      createSlave("new", {}, { configured: false, connected: false }),
    ];
    expect(EtherCAT.Device.findReplacements(slaves)).toEqual([]);
  });
});
