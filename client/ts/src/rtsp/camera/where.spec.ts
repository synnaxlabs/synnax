// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { group } from "@/group";
import { rtsp } from "@/rtsp";
import { vectors } from "@/testutil/vectors";

describe("whereZ", () => {
  const { records, cases } = vectors.read(
    "rtspCameras",
    rtsp.camera.cameraZ,
    rtsp.camera.whereZ,
  );

  it.each(cases)("should parse the where of $name", ({ where }) => {
    expect(rtsp.camera.whereZ.safeParse(where).success).toBe(true);
  });

  it.each(cases.filter(({ serverComputed }) => serverComputed !== true))(
    "should match the records of $name",
    ({ where, expected }) => {
      const parsed = rtsp.camera.whereZ.parse(where);
      const matched = records
        .filter(([, record]) => rtsp.camera.matches(group.MEMBER_LINES, record, parsed))
        .map(([alias]) => alias);
      expect(matched.sort()).toEqual([...expected].sort());
    },
  );

  it("should mark a where with a regex as server-computed", () => {
    expect(
      rtsp.camera.serverComputed(group.MEMBER_LINES, { name: { regex: "^B" } }),
    ).toBe(true);
    expect(rtsp.camera.serverComputed(group.MEMBER_LINES, { name: { eq: "B" } })).toBe(
      false,
    );
  });

  it("should reject a where on a field the filter does not have", () => {
    expect(rtsp.camera.whereZ.safeParse({ host: { eq: "x" } }).success).toBe(false);
  });
});

describe("compareCursors", () => {
  const [low, high] = [uuid.create(), uuid.create()].sort(compare.uuids);
  const record = (key: string, name: string): rtsp.camera.Camera =>
    rtsp.camera.cameraZ.parse({
      key,
      rack: 1,
      name,
      address: { host: "camera.example.com" },
    });

  it("should order names by lower case, then by key", () => {
    const order: rtsp.camera.Order = { field: "name", descending: false };
    const positions = [
      record(high, "alpha"),
      record(low, "Beta"),
      record(low, "ALPHA"),
    ].map((r) => rtsp.camera.cursor(r, order));
    positions.sort((a, b) => rtsp.camera.compareCursors(a, b, order));
    expect(positions).toEqual([
      { key: low, name: "ALPHA" },
      { key: high, name: "alpha" },
      { key: low, name: "Beta" },
    ]);
  });

  it("should reverse the order and the key tie when descending", () => {
    const order: rtsp.camera.Order = { field: "name", descending: true };
    const early = rtsp.camera.cursor(record(low, "a"), order);
    const tie = rtsp.camera.cursor(record(high, "a"), order);
    const late = rtsp.camera.cursor(record(low, "b"), order);
    expect(
      [early, late, tie].sort((a, b) => rtsp.camera.compareCursors(a, b, order)),
    ).toEqual([late, tie, early]);
  });

  it("should return 0 for the same position", () => {
    const order: rtsp.camera.Order = { field: "name", descending: false };
    const a = rtsp.camera.cursor(record(low, "a"), order);
    expect(rtsp.camera.compareCursors(a, { ...a }, order)).toBe(0);
  });

  it("should order by key alone with no order", () => {
    const positions = [record(high, "a"), record(low, "b")].map((r) =>
      rtsp.camera.cursor(r),
    );
    expect(positions).toEqual([{ key: high }, { key: low }]);
    expect(positions.sort((a, b) => rtsp.camera.compareCursors(a, b))).toEqual([
      { key: low },
      { key: high },
    ]);
  });

  it("should throw for a position with no name", () => {
    const order: rtsp.camera.Order = { field: "name", descending: false };
    expect(() =>
      rtsp.camera.compareCursors({ key: low }, { key: high, name: "a" }, order),
    ).toThrow("a cursor has no name");
  });
});
