// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Version } from "@/platform/version";

describe("version format", () => {
  it.each([
    ["a release", "0.62.1", "v0.62.1"],
    ["a release candidate", "0.63.0-rc.2", "v0.63.0-rc.2"],
    ["a dev build with no known commit", "0.0.0", "dev build"],
    ["a dev build", "0.0.0-dev.b0fd339", "dev build b0fd339"],
    [
      "a dev build with changes",
      "0.0.0-dev.b0fd339-modified",
      "dev build b0fd339-modified",
    ],
    [
      "a dev build from CI, with the release before it",
      "0.0.0-dev.0.62.0.b0fd339",
      "dev build 0.62.0.b0fd339",
    ],
  ])("should show %s", (_, version, expected) => {
    expect(Version.format(version)).toBe(expected);
  });
});
