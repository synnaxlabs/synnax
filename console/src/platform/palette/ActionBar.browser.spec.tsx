// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Palette } from "@/platform/palette";
import { disableActEnvironment, renderWithConsole } from "@/testutil";

// The bar measures itself on the schedule of the browser's resize observer, which no
// act can wrap.
disableActEnvironment();

const LABELS = ["Open", "Open beside", "Plot", "Rename"];
const ALL = [...LABELS, "More"];

const ACTIONS: Palette.Action[] = (["enter", "beside", "alt", "rename"] as const).map(
  (slot, i) => ({ slot, label: LABELS[i], onClick: () => {} }),
);

const Bar = ({ width }: { width: number }): ReactElement => {
  const staticProps = List.useStaticData<string, { key: string }>({ data: [] });
  return (
    <Select.Frame<string, { key: string }>
      {...staticProps}
      value={undefined}
      onChange={() => {}}
    >
      <div style={{ display: "flex", flexDirection: "column", width }}>
        <Palette.ActionBar actions={ACTIONS} />
      </div>
    </Select.Frame>
  );
};

const WIDE = 2000;

/** @returns the buttons a person can see, by name. A folded action is hidden. */
const shown = (): string[] =>
  ALL.filter((name) => screen.queryByRole("button", { name }) != null);

const widthOf = (name: string): number =>
  screen.getByRole("button", { name }).getBoundingClientRect().width;

describe("Palette.ActionBar", () => {
  it("should show every action when all of them fit", async () => {
    await renderWithConsole(<Bar width={WIDE} />);
    await expect.poll(shown).toEqual(ALL);
  });

  it("should fold the actions that do not fit into More, last ones first", async () => {
    const { rerender } = await renderWithConsole(<Bar width={WIDE} />);
    await expect.poll(shown).toEqual(ALL);
    // Half of Plot is more than the gap before More, and less than all of Plot.
    const width =
      widthOf("Open") + widthOf("Open beside") + widthOf("Plot") / 2 + widthOf("More");
    rerender(<Bar width={width} />);
    await expect.poll(shown).toEqual(["Open", "Open beside", "More"]);
  });

  it("should keep the first action when no other action fits", async () => {
    await renderWithConsole(<Bar width={1} />);
    await expect.poll(shown).toEqual(["Open", "More"]);
  });

  it("should show the folded actions again when the bar grows", async () => {
    const { rerender } = await renderWithConsole(<Bar width={1} />);
    await expect.poll(shown).toEqual(["Open", "More"]);
    rerender(<Bar width={WIDE} />);
    await expect.poll(shown).toEqual(ALL);
  });
});
