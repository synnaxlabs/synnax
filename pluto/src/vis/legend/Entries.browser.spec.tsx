// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Legend } from "@/vis/legend";

describe("Legend entries", () => {
  it.each([
    { swatch: "a line", index: 1 },
    { swatch: "a range", index: 0 },
  ])(
    "should end the hover when the picker of $swatch closes under the pointer",
    async ({ index }) => {
      const onHoverChange = vi.fn();
      const { container } = await renderThemed(
        <Shortcut.Provider>
          <Legend.Grouped
            nested
            data={[
              {
                key: "r",
                name: "Range",
                color: "#ff0000",
                data: [{ key: "a", label: "a", color: "#00ff00" }],
              },
            ]}
            onColorChange={vi.fn()}
            onGroupColorChange={vi.fn()}
            onHoverChange={onHoverChange}
          />
        </Shortcut.Provider>,
      );
      const swatches = container.querySelectorAll(".lyra-color-swatch");
      expect(swatches).toHaveLength(2);
      await userEvent.click(swatches[index]);
      await userEvent.hover(await screen.findByRole("dialog"));
      await userEvent.keyboard("{Escape}");
      await vi.waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(onHoverChange).toHaveBeenLastCalledWith(null);
    },
  );
});
