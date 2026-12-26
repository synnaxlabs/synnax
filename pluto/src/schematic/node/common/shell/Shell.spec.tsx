// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Channel } from "@/channel";
import { Grid } from "@/schematic/node/common/grid";
import { Shell } from "@/schematic/node/common/shell";
import { render } from "@/testutil";

const CONFIG = schematic.labeledConfigZ.parse({
  places: { items: [{ item: "control", side: "top" }] },
});

const Shelled = (props: Partial<Shell.ShellProps>): ReactElement => (
  <ReactFlowProvider>
    <Haul.Provider>
      <Shell.Shell
        nodeKey="node"
        name="XV-1"
        onNameChange={vi.fn()}
        onConfigChange={vi.fn()}
        selected={false}
        config={CONFIG}
        {...props}
      >
        {props.children ?? <div data-testid="body" />}
      </Shell.Shell>
    </Haul.Provider>
  </ReactFlowProvider>
);

const CONTROL = (
  <Grid.Item itemKey="control" location="bottom">
    <span>icon</span>
  </Grid.Item>
);

const isBefore = (a: Element, b: Element): boolean =>
  (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;

describe("Shell", () => {
  it("should show the name of the node on its label", () => {
    const { getByText } = render(<Shelled />);
    getByText("XV-1");
  });

  // An item that a person placed keeps its order with a label that nobody placed.
  it("should put its label before an item on the same side", () => {
    const { getByText } = render(<Shelled>{CONTROL}</Shelled>);
    expect(isBefore(getByText("XV-1"), getByText("icon"))).toBe(true);
  });

  it("should put a leading item before its label on the same side", () => {
    const { getByText } = render(<Shelled leading={CONTROL} />);
    expect(isBefore(getByText("icon"), getByText("XV-1"))).toBe(true);
  });

  it("should note a deleted channel", () => {
    const { queryByText, rerender } = render(<Shelled />);
    expect(queryByText(Channel.DELETED_TEXT)).toBeNull();
    rerender(<Shelled deleted />);
    expect(queryByText(Channel.DELETED_TEXT)).not.toBeNull();
  });

  it.each([
    ["Stale", { stale: true }],
    ["Unknown", { unknown: true }],
  ])("should show the %s badge only while it applies", (name, props) => {
    const { queryByRole, rerender } = render(<Shelled />);
    expect(queryByRole("img", { name })).toBeNull();
    rerender(<Shelled {...props} />);
    expect(queryByRole("img", { name })).not.toBeNull();
  });

  // A drag gives the symbols that draw on the canvas a new position on each frame.
  it("should not draw its grid again for a new position alone", () => {
    const place = vi.fn(() => null);
    const props = { grid: { place }, onConfigChange: vi.fn(), onNameChange: vi.fn() };
    const moved = (x: number) => ({ ...props, position: { x, y: 0 } });
    const { rerender } = render(<Shelled {...moved(0)} />);
    const before = place.mock.calls.length;
    expect(before).toBeGreaterThan(0);
    rerender(<Shelled {...moved(10)} />);
    expect(place.mock.calls).toHaveLength(before);
  });
});
