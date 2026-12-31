// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { TimeRange, TimeStamp, uuid } from "@synnaxlabs/x";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { SavedData } from "@/platform/saved-data";
import { createConsoleWrapper } from "@/testutil";

const between = (start: number, end: number): TimeRange =>
  new TimeRange(TimeStamp.seconds(start), TimeStamp.seconds(end));

const STORED = between(0, 1000);
const RANGES: SavedData.DrawnRange[] = [
  { key: uuid.create(), name: "First", timeRange: between(100, 400) },
  { key: uuid.create(), name: "Second", timeRange: between(600, 900) },
];

const Harness = ({
  isDimmed,
}: Pick<SavedData.TimelineProps, "isDimmed">): ReactElement => {
  const [hovered, setHovered] = useState<ranger.Key>();
  const timeline = SavedData.useTimeline({
    channels: [],
    stored: STORED,
    ranges: RANGES,
    pieces: [],
  });
  return (
    <SavedData.Timeline
      timeline={timeline}
      hovered={hovered}
      isDimmed={isDimmed}
      bars={null}
      chips={[]}
      onHover={setHovered}
    >
      {timeline.pointer != null && `Pointer at ${timeline.pointer.x}`}
    </SavedData.Timeline>
  );
};

describe("Timeline", () => {
  it("should draw the ranges again only when the pointer goes to another one", async () => {
    const { wrapper } = await createConsoleWrapper({ client: null });
    // The timeline asks this about each range that it draws.
    const isDimmed = vi.fn(() => false);
    render(<Harness isDimmed={isDimmed} />, { wrapper });
    const name = await screen.findByText("Second");
    const surface = screen.getByRole("group", { name: "Saved data over time" });
    await waitFor(() => expect(surface.getAttribute("aria-busy")).toBe("false"));
    const { left, bottom } = surface.getBoundingClientRect();
    isDimmed.mockClear();
    for (const x of [200, 210, 220]) {
      fireEvent.pointerMove(surface, { clientX: left + x, clientY: bottom - 60 });
      expect(await screen.findByText(`Pointer at ${x}`)).toBeTruthy();
    }
    expect(isDimmed).not.toHaveBeenCalled();
    const box = name.getBoundingClientRect();
    fireEvent.pointerMove(surface, { clientX: box.left + 2, clientY: box.top + 2 });
    await waitFor(() => expect(isDimmed).toHaveBeenCalled());
  });
});
