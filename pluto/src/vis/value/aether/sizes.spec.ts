// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { text } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { value } from "@/vis/value/aether";

const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);

const sizeOf = (level: text.Level): number => theme.fontSize(THEME, level);

describe("sizes", () => {
  describe("unitsLook", () => {
    it.each<text.Level>(["h1", "h2", "h3", "h4", "h5", "small"])(
      "should draw the units of a number at %s one level down",
      (level) =>
        expect(value.unitsLook(sizeOf(level))).toEqual({
          size: sizeOf(text.downLevel(level)),
          weight: 400,
        }),
    );

    it("should draw the units smaller than the number at every size", () => {
      for (let size = 8; size <= 120; size++)
        expect(value.unitsLook(size).size).toBeLessThan(size);
    });
  });
});
