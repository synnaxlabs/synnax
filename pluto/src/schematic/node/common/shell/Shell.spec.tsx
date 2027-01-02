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
import { scheduler } from "@synnaxlabs/x";
import { act, fireEvent, within } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Grid } from "@/schematic/node/common/grid";
import { Shell } from "@/schematic/node/common/shell";
import { render } from "@/testutil";
import { Problem } from "@/vis/problem";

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

  it.each([
    ["Stale", { stale: [1] }],
    ["Unknown", { missing: [1] }],
    ["Unknown", { unmatched: [1] }],
    ["Unknown", { unreadable: [1] }],
    ["Deleted channel", { deleted: [1] }],
    ["Not applied", { unapplied: true }],
  ])("should show the %s badge only while it applies", (name, props) => {
    const { queryByRole, rerender } = render(<Shelled />);
    expect(queryByRole("img", { name })).toBeNull();
    rerender(<Shelled {...props} />);
    expect(queryByRole("img", { name })).not.toBeNull();
  });

  it.each([
    ["alone for one channel", [1], ["Deleted channel"]],
    ["beside the problems of another", [1, 2], ["Deleted channel", "Stale", "Unknown"]],
  ])("should show the badge of a deleted channel %s", (_, lost, shown) => {
    const { getAllByRole } = render(
      <Shelled stale={lost} missing={lost} unreadable={lost} deleted={[1]} />,
    );
    expect(getAllByRole("img").map((img) => img.getAttribute("aria-label"))).toEqual(
      shown,
    );
  });

  it("should keep a rename in progress when a badge comes and goes", () => {
    const onNameChange = vi.fn();
    const { getByText, getByRole, rerender } = render(
      <Shelled onNameChange={onNameChange} />,
    );
    const field = getByText("XV-1");
    fireEvent.doubleClick(field);
    field.innerText = "XV-2";
    rerender(<Shelled onNameChange={onNameChange} stale={[1]} />);
    expect(field.contains(getByRole("img", { name: "Stale" }))).toBe(false);
    rerender(<Shelled onNameChange={onNameChange} />);
    expect(getByText("XV-2")).toBe(field);
    expect(field.getAttribute("contenteditable")).toBe("true");
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onNameChange).toHaveBeenCalledExactlyOnceWith("XV-2");
  });

  it("should give the first sample a second to arrive", () => {
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const { queryByRole } = render(
      <Problem.Provider visible editable={false}>
        <Shelled missing={[1]} />
      </Problem.Provider>,
    );
    const wait = (ms: number): void =>
      act(() => {
        vi.advanceTimersByTime(ms);
      });
    wait(900);
    expect(queryByRole("img", { name: "Unknown" })).toBeNull();
    wait(200);
    expect(queryByRole("img", { name: "Unknown" })).not.toBeNull();
  });

  describe("badge of a symbol with no name", () => {
    interface PairProps {
      /** The named symbol, or none. */
      named?: Partial<Shell.ShellProps>;
      unnamed: Partial<Shell.ShellProps>;
    }

    const Pair = ({ named, unnamed }: PairProps): ReactElement => (
      <Problem.Provider visible editable={false}>
        {named != null && <Shelled nodeKey="named" {...named} />}
        <div data-testid="unnamed">
          <Shelled nodeKey="unnamed" name="" {...unnamed} />
        </div>
      </Problem.Provider>
    );

    const shownOn = (el: HTMLElement): Array<string | null> =>
      within(el)
        .queryAllByRole("img")
        .map((img) => img.getAttribute("aria-label"));

    type Case = [
      string,
      Partial<Shell.ShellProps>,
      Partial<Shell.ShellProps>,
      string[],
    ];

    it.each<Case>([
      ["the same problem of the channel", { stale: [1] }, { stale: [1] }, []],
      ["another problem of the channel", { unmatched: [1] }, { stale: [1] }, ["Stale"]],
      ["the problem of another channel", { stale: [2] }, { stale: [1] }, ["Stale"]],
      ["one of its two channels", { stale: [1] }, { stale: [1, 2] }, ["Stale"]],
      [
        "one of its two problems",
        { stale: [1] },
        { stale: [1], unmatched: [1] },
        ["Unknown"],
      ],
      [
        "a local value like its own",
        { unmatched: [0] },
        { unmatched: [0] },
        ["Unknown"],
      ],
      ["the same deleted channel", { deleted: [1] }, { deleted: [1], stale: [1] }, []],
      [
        "another deleted channel",
        { deleted: [2] },
        { deleted: [1] },
        ["Deleted channel"],
      ],
      ["nothing", {}, { stale: [1] }, ["Stale"]],
    ])("should count on a named symbol that shows %s", (_, named, unnamed, shown) => {
      const { getByTestId } = render(<Pair named={named} unnamed={unnamed} />);
      expect(shownOn(getByTestId("unnamed"))).toEqual(shown);
    });

    it("should come back when the named symbol stops showing the problem", async () => {
      const problem = { stale: [1] };
      const { getByTestId, rerender } = render(
        <Pair named={problem} unnamed={problem} />,
      );
      const expectShown = async (shown: string[]): Promise<void> => {
        await act(async () => await scheduler.nextFrame());
        expect(shownOn(getByTestId("unnamed"))).toEqual(shown);
      };
      await expectShown([]);
      rerender(<Pair named={{}} unnamed={problem} />);
      await expectShown(["Stale"]);
      rerender(<Pair named={problem} unnamed={problem} />);
      await expectShown([]);
      rerender(<Pair named={{ ...problem, name: "" }} unnamed={problem} />);
      await expectShown(["Stale"]);
      rerender(<Pair named={problem} unnamed={problem} />);
      await expectShown([]);
      rerender(<Pair unnamed={problem} />);
      await expectShown(["Stale"]);
    });

    it("should show on each of two symbols with no name", () => {
      const { getAllByRole } = render(
        <Pair named={{ name: "", stale: [1] }} unnamed={{ stale: [1] }} />,
      );
      expect(getAllByRole("img", { name: "Stale" })).toHaveLength(2);
    });
  });

  // A drag gives the symbols that draw on the canvas a new position on each frame, and
  // each draw of a symbol lists its problems again.
  it("should not draw its grid again for a new position alone", () => {
    const place = vi.fn(() => null);
    const props = { grid: { place }, onConfigChange: vi.fn(), onNameChange: vi.fn() };
    const moved = (x: number) => ({ ...props, stale: [1], position: { x, y: 0 } });
    const { rerender } = render(<Shelled {...moved(0)} />);
    const before = place.mock.calls.length;
    expect(before).toBeGreaterThan(0);
    rerender(<Shelled {...moved(10)} />);
    expect(place.mock.calls).toHaveLength(before);
  });
});
