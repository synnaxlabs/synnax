// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { CoreLink } from "@/platform/core-link";

describe("CoreLink.showBackupsLabel", () => {
  it.each([
    [1, "Show"],
    [7, "Show all 7"],
  ])("should label the list of %i backups", (count, label) => {
    expect(CoreLink.showBackupsLabel(count)).toBe(label);
  });
});
