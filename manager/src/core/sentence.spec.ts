// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Core } from "@/core";

describe("Core.toSentence", () => {
  it.each([
    ["the service did not stop in time", "The service did not stop in time."],
    ["Access is denied.", "Access is denied."],
    ["open /etc/synnax: no such file", "Open /etc/synnax: no such file."],
    [
      "nginx.exe is another program. Close it",
      "nginx.exe is another program. Close it.",
    ],
    ["/etc/synnax is not a folder\n", "/etc/synnax is not a folder."],
    ["", ""],
  ])("should show %j as %j", (error, sentence) => {
    expect(Core.toSentence(error)).toBe(sentence);
  });
});
