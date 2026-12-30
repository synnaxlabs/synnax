// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Address } from "@/platform/address";

const messageOf = (value: unknown): string | undefined =>
  Address.portZ.safeParse(value).error?.issues[0]?.message;

describe("portZ", () => {
  it.each([1, 9090, 65535])("should accept port %d", (port) => {
    expect(Address.portZ.parse(port)).toEqual(port);
  });

  it("should take a port typed as text", () => {
    expect(Address.portZ.parse("9090")).toEqual(9090);
  });

  it("should ask for a port when it is 0, which an empty input holds", () => {
    expect(messageOf(0)).toEqual("Port is required");
  });

  it.each([-1, 65536, 70000])("should refuse port %d", (port) => {
    expect(messageOf(port)).toEqual("Port must be between 1 and 65535");
  });

  it("should refuse a port that is not a whole number", () => {
    expect(messageOf(9090.5)).toEqual("Port must be a whole number");
  });

  it("should refuse a port that is not a number", () => {
    expect(messageOf("abc")).toEqual("Port is required");
  });
});
