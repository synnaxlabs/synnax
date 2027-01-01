// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Status } from "@/status";

describe("fromException", () => {
  it("should start the error text with a capital", () => {
    const err = new Error("disk is full", { cause: new Error("no space") });
    expect(Status.fromException(err, "Failed to save").description).toBe(
      "Disk is full: no space",
    );
  });

  it("should put a cause after a full sentence as a new sentence", () => {
    const err = new Error("The disk is full.", { cause: new Error("no space") });
    expect(Status.fromException(err, "Failed to save").description).toBe(
      "The disk is full. No space",
    );
  });

  it("should keep the case of a quoted value at the start of the error", () => {
    const err = new Error('"pump" is taken');
    expect(Status.fromException(err, "Failed to save").description).toBe(
      '"pump" is taken',
    );
  });

  it("should put the description of the heading before the error", () => {
    const stat = Status.fromException(new Error("Disk is full"), {
      message: "Failed to save",
      name: "Pump",
      description: "Free some space.",
    });
    expect(stat).toMatchObject({
      variant: "error",
      message: "Failed to save",
      name: "Pump",
      description: "Free some space. Disk is full",
    });
  });
});

describe("inlineCode", () => {
  it("should wrap text in backticks", () => {
    expect(Status.inlineCode("/opt/synnax")).toBe("`/opt/synnax`");
  });

  it.each(["", "a`b", "a\nb"])("should leave %j plain", (text) => {
    expect(Status.inlineCode(text)).toBe(text);
  });
});
