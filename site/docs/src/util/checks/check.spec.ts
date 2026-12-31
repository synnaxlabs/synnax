// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { heading } from "@/util/checks/check";

describe("heading", () => {
  it("should name the warnings with the check's warning text", () => {
    expect(heading({ name: "clients", warning: "blocks lack a reason" }, 3)).toBe(
      "3 blocks lack a reason",
    );
  });

  it("should fall back to the check's name", () => {
    expect(heading({ name: "links" }, 1)).toBe("1 links warnings");
  });
});
