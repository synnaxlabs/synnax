// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight } from "@synnaxlabs/lyra/styletest";
import { fireEvent } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { FileDrop } from "@/feature/schematic/symbol/edit/FileDrop";
import { FileDragSource, startFileDrag } from "@/platform/fs/testutil";
import { renderWithConsole } from "@/testutil";

describe("FileDrop", () => {
  it.each([
    { name: "the empty card", enabled: true },
    { name: "the canvas", enabled: false },
  ])("should draw the drop highlight over $name", async ({ enabled }) => {
    const { container } = await renderWithConsole(
      <Haul.Provider>
        <FileDragSource />
        <div className="console-symbol-editor">
          <FileDrop onContentsChange={vi.fn()} enabled={enabled}>
            <div className="console-schematic-preview-theme-container" />
          </FileDrop>
        </div>
      </Haul.Provider>,
    );
    const zone = container.querySelector(".console-schematic-file-drop");
    if (zone == null) throw new Error("the file drop did not render");
    startFileDrag();
    fireEvent.dragEnter(zone, { dataTransfer: new DataTransfer() });
    expect(dropHighlight(zone)).toBe("strong");
    // The opaque children paint at level 0 of the zone, so the overlay sits above it.
    expect(Number(getComputedStyle(zone, "::before").zIndex)).toBeGreaterThan(0);
  });
});
