// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import type { Member } from "@/feature/cluster/members";
import { Picture } from "@/feature/cluster/Picture";
import { createLoad, createMember } from "@/feature/cluster/testutil";

// A test cannot fill the disk of a Core, so these draw the picture from made-up loads.
const createPicture = (
  members: Member[],
  width: number = 1100,
  height: number = 700,
): ReactElement => {
  const space = { width, height };
  return (
    <div style={{ ...space, display: "flex" }}>
      <Picture
        cluster={{ members, pairs: [] }}
        now={TimeStamp.now()}
        space={space}
        reserved={space}
        chosen={null}
        lit={null}
        onChoose={vi.fn()}
      />
    </div>
  );
};

describe("Picture", () => {
  it.each([
    ["a large", "Disk full in 80 min", 1100, 700],
    ["a small", "Full in 80 min", 480, 400],
  ])("should keep a problem in one line in %s circle", (_, text, width, height) => {
    const load = createLoad({ diskFullIn: TimeSpan.minutes(80) });
    const members = ["Turbine hall", "Pump room", "Tank farm"].map((name) =>
      createMember(name, { load }),
    );
    render(createPicture(members, width, height));
    for (const note of screen.getAllByText(text)) {
      const line = document.createRange();
      line.selectNodeContents(note);
      expect(line.getClientRects()).toHaveLength(1);
      const circle = note.closest("button")?.getBoundingClientRect();
      expect(note.getBoundingClientRect().width).toBeLessThan(
        0.8 * (circle?.width ?? 0),
      );
    }
    // Who cannot see the circle hears the whole text.
    expect(
      screen.getByRole("button", { name: /Pump room.*Disk full in 80 min/ }),
    ).toBeTruthy();
  });

  it("should show one value of each Core while the pointer is on its name", () => {
    render(
      createPicture([
        createMember("Turbine hall"),
        createMember("Pump room", {
          load: createLoad({ disk: undefined, filling: undefined }),
        }),
        createMember("Tank farm", { load: createLoad({ filling: undefined }) }),
      ]),
    );
    const values = (): string[] =>
      ["Turbine hall", "Pump room", "Tank farm"].map(
        (name) =>
          screen
            .getByRole("button", { name: new RegExp(name) })
            .getAttribute("aria-label")
            ?.slice(name.length + 1) ?? "",
      );
    const before = values();
    fireEvent.pointerEnter(screen.getByText("Disk"));
    expect(values()).toEqual(["Disk 60%", "Disk not reported", "Disk 60%"]);
    fireEvent.pointerLeave(screen.getByText("Disk"));
    expect(values()).toEqual(before);
    fireEvent.pointerEnter(screen.getByText("Disk, next 24 hours"));
    expect(values()).toEqual(["+20% in 24 h", "Disk not reported", "Not known yet"]);
  });

  it("should show the rates again when the ring under the pointer goes away", () => {
    const pumps = createMember("Pump room");
    const { rerender } = render(
      createPicture([createMember("Turbine hall"), pumps], 380, 380),
    );
    const core = screen.getByRole("button", { name: /Turbine hall/ });
    const { left, top, width } = core.getBoundingClientRect();
    const ring = document.elementFromPoint(left + width / 2, top + 0.03 * width);
    if (ring == null) throw new Error("no ring at the top of the circle");
    fireEvent.pointerEnter(ring);
    screen.getByRole("button", { name: "Pump room Disk 60%" });
    rerender(
      createPicture(
        [createMember("Turbine hall", { load: undefined }), pumps],
        380,
        380,
      ),
    );
    expect(screen.queryByRole("button", { name: /Disk 60%/ })).toBeNull();
  });
});
