// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { CoreLink } from "@/feature/core-link";

const link = uuid.create();

describe("CoreLink.Task types", () => {
  describe("deployCopyConfigZ", () => {
    it("should take a config that copies the whole Core", () => {
      const parsed = CoreLink.Task.deployCopyConfigZ.safeParse({
        link,
        sources: [{ every: 1, excluded: false }],
      });
      expect(parsed.success).toBe(true);
    });

    it.each([
      ["no source", []],
      ["only a source that is not copied", [{ every: 1, excluded: true }]],
    ])("should refuse %s", (_, sources) => {
      const parsed = CoreLink.Task.deployCopyConfigZ.safeParse({ link, sources });
      expect(parsed.error?.issues).toEqual([
        expect.objectContaining({
          path: ["sources"],
          message: "Choose something to copy",
        }),
      ]);
    });
  });
});
