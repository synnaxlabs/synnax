// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import fs from "node:fs";
import os from "node:os";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { readFloors, writeFloors } from "./floors";

const KEY = {
  host: "server-3",
  browser: "chromium 159",
  renderer: "gpu",
  glRenderer: "Intel UHD 770",
  pairs: 20,
  version: 2,
};
const DATE = new Date("2026-12-08T12:00:00Z");

describe("bench floors", () => {
  let dir: string;
  let file: string;

  beforeEach(() => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), "bench-floors-"));
    file = path.join(dir, "floors.json");
  });

  afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

  it("should read no floors from a missing file", () => {
    expect(readFloors(file, KEY)).toEqual({});
  });

  it("should keep the floors of the cases that a later check did not measure", () => {
    writeFloors(
      file,
      KEY,
      { "live 1 lines": { cpu: 0.02 }, table: { cpu: 0.03 } },
      DATE,
    );
    writeFloors(file, KEY, { "hover 1 lines": { cpu: 0.05 } }, DATE);
    expect(readFloors(file, KEY)).toEqual({
      "live 1 lines": { cpu: 0.02 },
      table: { cpu: 0.03 },
      "hover 1 lines": { cpu: 0.05 },
    });
  });

  it("should replace the floors of a case that a later check measured again", () => {
    writeFloors(file, KEY, { table: { cpu: 0.03, gpu: 0.04 } }, DATE);
    writeFloors(file, KEY, { table: { cpu: 0.01 } }, DATE);
    expect(readFloors(file, KEY)).toEqual({ table: { cpu: 0.01 } });
  });

  it("should keep the floors of each renderer and count of pairs apart", () => {
    const software = { ...KEY, renderer: "software" };
    writeFloors(file, KEY, { table: { cpu: 0.03 } }, DATE);
    writeFloors(file, software, { table: { cpu: 0.2 } }, DATE);
    writeFloors(file, { ...KEY, pairs: 12 }, { table: { cpu: 0.05 } }, DATE);
    expect(readFloors(file, KEY)).toEqual({ table: { cpu: 0.03 } });
    expect(readFloors(file, software)).toEqual({ table: { cpu: 0.2 } });
  });

  it("should keep the floors of two GPUs of one host apart", () => {
    const nvidia = { ...KEY, glRenderer: "NVIDIA RTX A2000" };
    writeFloors(file, KEY, { table: { cpu: 0.03 } }, DATE);
    writeFloors(file, nvidia, { table: { cpu: 0.08 } }, DATE);
    expect(readFloors(file, KEY)).toEqual({ table: { cpu: 0.03 } });
    expect(readFloors(file, nvidia)).toEqual({ table: { cpu: 0.08 } });
  });

  it("should not read a floor whose record names no GPU", () => {
    const { glRenderer: _, ...older } = KEY;
    const record = {
      ...older,
      cases: { table: { date: DATE, floors: { cpu: 0.03 } } },
    };
    fs.writeFileSync(file, JSON.stringify({ "server-3|chromium 159|gpu|20": record }));
    expect(readFloors(file, KEY)).toEqual({});
  });

  it("should not read a floor of another bench version", () => {
    writeFloors(file, { ...KEY, version: 1 }, { pan: { cpu: 0.03 } }, DATE);
    const { version: _, ...older } = KEY;
    const record = { ...older, cases: { pan: { date: DATE, floors: { cpu: 0.03 } } } };
    const unversioned = "server-3|chromium 159|gpu|Intel UHD 770|20";
    const records = JSON.parse(fs.readFileSync(file, "utf8"));
    fs.writeFileSync(file, JSON.stringify({ ...records, [unversioned]: record }));
    expect(readFloors(file, KEY)).toEqual({});
  });

  it("should read an infinite floor back", () => {
    writeFloors(file, KEY, { resize: { "frames per s": Infinity } }, DATE);
    expect(readFloors(file, KEY).resize["frames per s"]).toBe(Infinity);
  });
});
