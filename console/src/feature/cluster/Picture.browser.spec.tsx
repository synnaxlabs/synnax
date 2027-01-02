// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Size, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Cluster } from "@/feature/cluster/members";
import { Picture } from "@/feature/cluster/Picture";

// A test cannot fill the disk of a Core, so these draw the picture from made-up loads.
const createCluster = (): Cluster => ({
  members: ["Turbine hall", "Pump room", "Tank farm"].map((name) => ({
    key: name,
    name,
    state: "connected",
    message: "Connected",
    failed: [],
    kept: [],
    load: {
      cpu: 10,
      memory: 20,
      recording: Size.kilobytes(300),
      disk: {
        size: Size.gigabytes(100),
        free: Size.gigabytes(40),
        reserve: Size.gigabytes(10),
      },
      filling: Size.gigabytes(60),
      diskFullIn: TimeSpan.minutes(80),
    },
  })),
  pairs: [],
});

const renderPicture = (width: number, height: number): void => {
  const space = { width, height };
  render(
    <Picture
      cluster={createCluster()}
      now={TimeStamp.now()}
      space={space}
      reserved={space}
      chosen={null}
      lit={null}
      onChoose={vi.fn()}
    />,
  );
};

describe("Picture", () => {
  it.each([
    ["a large", "Disk full in 80 min", 1100, 700],
    ["a small", "Full in 80 min", 480, 400],
  ])("should keep a problem in one line in %s circle", (_, text, width, height) => {
    renderPicture(width, height);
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
});
