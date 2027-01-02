// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it, vi } from "vitest";

import { Command } from "@/vis/command";

describe("Command.NumberField", () => {
  describe("the dashes of a field with no command", () => {
    const dashColor = async (disabled: boolean): Promise<string> => {
      const { getByRole } = await renderThemed(
        <Command.NumberField
          draft={Command.previewDraft<number>(null)}
          onSend={vi.fn()}
          disabled={disabled}
        />,
      );
      return getComputedStyle(getByRole("textbox").element(), "::placeholder").color;
    };

    it("should be as dark as those of a readout", async () => {
      expect(await dashColor(false)).toBe(resolve("var(--pluto-gray-l9)"));
    });

    it("should dim while the field is disabled", async () => {
      expect(await dashColor(true)).toBe(resolve("var(--pluto-text-disabled)"));
    });
  });
});
