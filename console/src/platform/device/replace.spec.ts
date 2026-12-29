// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import type { Found } from "@/platform/device/integration";
import { findReplaceable, findReplacements } from "@/platform/device/replace";

const create = (name: string, over: Partial<Found> = {}): Found => ({
  key: name,
  name,
  model: "t7",
  rack: 1,
  location: "",
  configured: true,
  connected: false,
  fit: "1/t7",
  ...over,
});

const names = (found: Found[]): string[] => found.map((d) => d.name);

describe("findReplacements", () => {
  const old = create("old");

  it("should list the unconfigured devices first, then in order of name", () => {
    const found = [
      old,
      create("b", { connected: true }),
      create("T7-10", { connected: true, configured: false }),
      create("a", { connected: true }),
      create("T7-9", { connected: true, configured: false }),
    ];
    expect(names(findReplacements(old, found))).toEqual(["T7-9", "T7-10", "a", "b"]);
  });

  it.each<[string, Partial<Found>]>([
    ["is not connected", { connected: false }],
    ["does not fit", { fit: "2/t7" }],
    ["is the old device", { key: old.key }],
  ])("should leave out a device that %s", (_, over) => {
    const other = create("new", { connected: true, configured: false, ...over });
    expect(findReplacements(old, [old, other])).toEqual([]);
  });

  it("should list a replacement when the old device is still connected", () => {
    const connected = create("old", { connected: true });
    const next = create("new", { connected: true, configured: false });
    expect(names(findReplacements(connected, [connected, next]))).toEqual(["new"]);
  });
});

describe("findReplaceable", () => {
  const device = create("new", { connected: true, configured: false });

  it("should list the disconnected devices that fit, in order of name", () => {
    const found = [create("DAQ 10"), device, create("DAQ 9")];
    expect(names(findReplaceable(device, found))).toEqual(["DAQ 9", "DAQ 10"]);
  });

  it.each<[string, Partial<Found>]>([
    ["is connected", { connected: true }],
    ["is not configured", { configured: false }],
    ["is turned off", { disabled: true }],
    ["does not fit", { fit: "2/t7" }],
  ])("should leave out an old device that %s", (_, over) => {
    expect(findReplaceable(device, [device, create("old", over)])).toEqual([]);
  });

  it.each<[string, Partial<Found>]>([
    ["is not connected", { connected: false }],
    ["is configured", { configured: true }],
  ])("should list none for a new device that %s", (_, over) => {
    const next = { ...device, ...over };
    expect(findReplaceable(next, [next, create("old")])).toEqual([]);
  });
});
