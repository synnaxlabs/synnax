// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";

const parse = (fields: Partial<channel.Payload>): channel.Payload =>
  channel.payloadZ.parse({ key: 1, name: "ch", dataType: DataType.FLOAT32, ...fields });

describe("resolveKindName", () => {
  it("should name an index channel", () => {
    const ch = parse({ dataType: DataType.TIMESTAMP, isIndex: true });
    expect(Channel.resolveKindName(ch)).toBe("Index");
  });

  it("should name a calculated channel", () => {
    const ch = parse({ calculated: true, expression: "return x + 1", virtual: true });
    expect(Channel.resolveKindName(ch)).toBe("Calculated");
  });

  it("should name a virtual channel that no calculation writes", () => {
    expect(Channel.resolveKindName(parse({ virtual: true }))).toBe("Virtual");
  });

  it("should return null for a channel that stores data against an index", () => {
    expect(Channel.resolveKindName(parse({ index: 2 }))).toBeNull();
  });
});
