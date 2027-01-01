// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeStamp, uuid } from "@synnaxlabs/x";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { SavedData } from "@/platform/saved-data";
import { createConsoleWrapper, getBySelector } from "@/testutil";

const LINES = Array.from({ length: 1000 }, (_, i): SavedData.RangeLine => ({
  key: uuid.create(),
  name: `Test ${i + 1}`,
  timeRange: new TimeRange(TimeStamp.seconds(i), TimeStamp.seconds(i + 1)),
  loss: "1 MB",
}));

const renderLosses = async ({
  lines = LINES,
  onHover = vi.fn(),
}: Partial<SavedData.RangeLossesProps> = {}): Promise<HTMLElement> => {
  const { wrapper } = await createConsoleWrapper({ client: null });
  const { container } = render(
    <SavedData.Outcome>
      <SavedData.Total title="1 GB" />
      <SavedData.RangeLosses
        heading="1000 ranges lose 1 GB"
        lines={lines}
        onHover={onHover}
      >
        <span>2 ranges are hidden.</span>
      </SavedData.RangeLosses>
    </SavedData.Outcome>,
    { wrapper },
  );
  return getBySelector<HTMLElement>(container, ".lyra-list__scroll");
};

const drawn = (): HTMLElement[] => screen.getAllByText(/^Test \d+$/);

describe("RangeLosses", () => {
  it("should draw only the lines in view, and the note after the last one", async () => {
    const list = await renderLosses();
    expect(screen.getByText("Test 1")).toBeTruthy();
    expect(drawn().length).toBeLessThan(50);
    list.scrollTop = list.scrollHeight;
    const last = await screen.findByText("Test 1000");
    expect(screen.queryByText("Test 1")).toBeNull();
    expect(drawn().length).toBeLessThan(50);
    const note = screen.getByText("2 ranges are hidden.");
    expect(note.getBoundingClientRect().bottom).toBeGreaterThan(
      last.getBoundingClientRect().bottom,
    );
  });

  it("should keep the note at the top left when it has no lines", async () => {
    const list = await renderLosses({ lines: [] });
    const box = list.getBoundingClientRect();
    const note = screen.getByText("2 ranges are hidden.").getBoundingClientRect();
    expect(note.left - box.left).toBeLessThan(5);
    expect(note.top - box.top).toBeLessThan(5);
  });

  it("should let the user select the note", async () => {
    const list = await renderLosses();
    expect(getComputedStyle(list).userSelect).toBe("text");
  });

  it("should name the range of a line that scrolls in under the pointer", async () => {
    const onHover = vi.fn();
    const list = await renderLosses({ onHover });
    list.scrollTop = list.scrollHeight;
    fireEvent.pointerEnter(await screen.findByText("Test 1000"));
    await waitFor(() => expect(onHover).toHaveBeenLastCalledWith(LINES[999].key));
    fireEvent.pointerLeave(list);
    expect(onHover).toHaveBeenLastCalledWith(undefined);
  });
});
