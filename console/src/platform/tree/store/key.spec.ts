// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Store } from "@/platform/tree/store";

const DEVICE: resource.ID = { type: "opcua_server", key: "a/b:c" };
const CHANNEL: resource.ID = { type: "channel", key: "12" };

describe("key", () => {
  it("should parse the record of a placed key back, whatever its parent", () => {
    const key = Store.createPlacedKey(DEVICE, CHANNEL);
    expect(Store.parseKey(key)).toEqual(CHANNEL);
    const slashed: resource.ID = { type: "group", key: "x/y" };
    expect(Store.parseKey(Store.createPlacedKey(DEVICE, slashed))).toEqual(slashed);
  });

  it("should keep the key of a node, and give the key of a record's ID", () => {
    const placed = Store.createPlacedKey(DEVICE, CHANNEL);
    expect(Store.toKey(placed)).toBe(placed);
    expect(Store.toKey(CHANNEL)).toBe("channel:12");
  });

  it("should parse the key of any other node as its ID", () => {
    expect(Store.parseKey("opcua_server:a/b:c")).toEqual(DEVICE);
  });

  it("should give each record once, and none for a node that loads more", () => {
    const placed = Store.createPlacedKey(DEVICE, CHANNEL);
    const more = Store.createMoreKey("group:x");
    expect(Store.parseKeys([placed, more, "channel:12", "channel:3"])).toEqual([
      CHANNEL,
      { type: "channel", key: "3" },
    ]);
  });
});
