// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, type label, type ranger } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { ClockProvider } from "@synnaxlabs/lyra/hooks";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Flux } from "@synnaxlabs/pluto";
import { color as xcolor, id, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { type ReactElement, useEffect } from "react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Tree } from "@/feature/range/tree";
import { createItemCounter } from "@/feature/range/tree/testutil";
import { createTestLabel } from "@/platform/label/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { countEditableText, createConsoleWrapper, renderSuspended } from "@/testutil";

const client = createTestClient();

const noop = () => {};

const { Items, counts, reset } = createItemCounter();

type Layout = "tree" | "list" | "timeline";

interface HarnessProps {
  label: label.Key;
  layout: Layout;
}

/** The ranges with the label as roots, in name order, with their children. */
const Harness = ({ label, layout }: HarnessProps): ReactElement => {
  const list = Flux.useList((c) => c.ranges, {
    name: "ranges",
    query: { where: { labels: [label] }, order: { field: "name", descending: false } },
  });
  useEffect(() => list.more(), []);
  const [expanded, toggle] = Tree.useExpanded();
  const tree = Tree.use({ roots: list.data, expanded });
  return (
    <Select.Frame
      multiple
      data={tree.nodes.map((n) => n.key)}
      getItem={list.getItem}
      subscribe={list.subscribe}
      value={[]}
      onChange={noop}
    >
      {layout === "timeline" ? (
        <Tree.DropProvider>
          <Tree.Layout
            layout="timeline"
            nodes={tree.nodes}
            expanded={expanded}
            onExpand={toggle}
            more={tree.more}
          />
        </Tree.DropProvider>
      ) : (
        <Items
          layout={layout}
          nodes={tree.nodes}
          expanded={expanded}
          onExpand={toggle}
          more={tree.more}
        />
      )}
    </Select.Frame>
  );
};

/** Creates the ranges a, b, and c with a new label. */
const createRanges = async (): Promise<{
  label: label.Key;
  ranges: ranger.Range[];
}> => {
  const { key } = await createTestLabel(client, {
    name: "tree",
    color: { type: "fixed", value: "#000000" },
  });
  const end = TimeStamp.now().sub(TimeSpan.days(1));
  const ranges = await Promise.all(
    ["a", "b", "c"].map(
      async (name) =>
        await createTestRange(client, {
          name,
          timeRange: new TimeRange(end.sub(TimeSpan.hours(1)), end),
          labels: [key],
        }),
    ),
  );
  return { label: key, ranges };
};

/**
 * Shows the tree and waits for its items to settle, then resets the count. The clock
 * stays at now, because each item renders again when midnight passes.
 */
const renderTree = async (
  label: label.Key,
  ranges: ranger.Range[],
  layout: Layout = "tree",
  now: TimeStamp = TimeStamp.now(),
): Promise<void> => {
  const clock = () => now;
  const { wrapper } = await createConsoleWrapper({ client });
  await renderSuspended(
    <ClockProvider value={clock}>
      <Harness label={label} layout={layout} />
    </ClockProvider>,
    { wrapper },
  );
  await waitFor(() =>
    ranges.forEach((r) => expect(countEditableText(List.itemNameID(r.key))).toBe(1)),
  );
  await act(async () => {});
  reset();
};

describe("range tree", () => {
  it("should show a short start for a narrow list", async () => {
    const { key } = await createTestLabel(client, {
      name: "short",
      color: { type: "fixed", value: "#000000" },
    });
    const now = TimeStamp.now();
    const old = now.sub(TimeSpan.days(400));
    const ranges = await Promise.all(
      [
        { name: "new", start: now },
        { name: "old", start: old },
      ].map(
        async ({ name, start }) =>
          await createTestRange(client, {
            name,
            timeRange: new TimeRange(start, start.add(TimeSpan.hours(1))),
            labels: [key],
          }),
      ),
    );
    await renderTree(key, ranges, "list", now);
    // A narrow list shows this form in place of the full start.
    const short = (name: string): string | null | undefined =>
      screen
        .getByText(name)
        .closest(".console-range-item")
        ?.querySelector(".console-range-item__start-compact")?.textContent;
    expect(short("new")).toBe(Telem.Text.formatTime(now, TimeSpan.MINUTE));
    expect(short("old")).toContain(String(old.localYear));
  });

  it.each<Layout>(["tree", "list"])(
    "should render only the item of a renamed range in the %s layout",
    async (layout) => {
      const { label, ranges } = await createRanges();
      await renderTree(label, ranges, layout);
      const [, b] = ranges;
      let sets = 0;
      const stop = client.ranges.onSet(({ key }) => {
        if (key === b.key) sets++;
      });
      onTestFinished(stop);
      await client.ranges.rename(b.key, "b2");
      await screen.findByText("b2");
      // The cache sets the range once for the rename and once for the Core's echo.
      await waitFor(() => expect(sets).toBeGreaterThanOrEqual(2));
      await act(async () => await new Promise(requestAnimationFrame));
      // How often the renamed item renders depends on when the Core answers, so only
      // which items render is fixed.
      expect([...counts.keys()]).toEqual([b.key]);
    },
  );

  it("should render no other item on expand", async () => {
    const { label, ranges } = await createRanges();
    // The ranges below an expanded range move, so the last range keeps all still.
    const c = ranges[2];
    const end = TimeStamp.now().sub(TimeSpan.days(1));
    const children = await client.ranges.create(
      ["x", "y"].map((name) => ({
        name,
        timeRange: new TimeRange(end.sub(TimeSpan.hours(1)), end),
        parent: c.key,
      })),
    );
    await renderTree(label, ranges);
    const item = screen.getByRole("listitem", { name: "c" });
    fireEvent.click(within(item).getByRole("button", { name: "Expand" }));
    await waitFor(() =>
      children.forEach((c) =>
        expect(countEditableText(List.itemNameID(c.key))).toBe(1),
      ),
    );
    await act(async () => {});
    expect(Object.fromEntries(counts)).toEqual({ [c.key]: 1 });
  });

  it("should repaint a bar when its named color changes", async () => {
    const named = await client.colors.create({
      name: `tree ${id.create()}`,
      light: "#123456",
    });
    const { key } = await createTestLabel(client, {
      name: "tree",
      color: { type: "fixed", value: "#000000" },
    });
    const end = TimeStamp.now().sub(TimeSpan.days(1));
    const rng = await createTestRange(client, {
      name: "a",
      timeRange: new TimeRange(end.sub(TimeSpan.hours(1)), end),
      labels: [key],
      color: { type: "named", key: named.key },
    });
    await renderTree(key, [rng], "timeline");
    const bar = screen.getByLabelText("Zoom to a");
    const painted = () => bar.style.getPropertyValue("--console-range-color");
    await waitFor(() => expect(painted()).toBe("#123456"));
    await client.colors.dispatch(named.key, [
      color.set({ path: ["light"], value: xcolor.construct("#654321") }),
    ]);
    await waitFor(() => expect(painted()).toBe("#654321"));
  });

  it("should change no lane when the timeline zooms", async () => {
    const { label, ranges } = await createRanges();
    await renderTree(label, ranges, "timeline");
    const changes: MutationRecord[] = [];
    const observer = new MutationObserver((records) => changes.push(...records));
    screen.getAllByRole("listitem").forEach((lane) =>
      observer.observe(lane, {
        attributes: true,
        childList: true,
        characterData: true,
        subtree: true,
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    await screen.findByRole("button", { name: "Fit all" });
    await act(async () => {});
    observer.disconnect();
    expect(changes).toEqual([]);
  });

  it("should render no existing item when a range is added", async () => {
    const { label, ranges } = await createRanges();
    await renderTree(label, ranges);
    const end = TimeStamp.now().sub(TimeSpan.days(1));
    await createTestRange(client, {
      name: "d",
      timeRange: new TimeRange(end.sub(TimeSpan.hours(1)), end),
      labels: [label],
    });
    await screen.findByText("d");
    await act(async () => {});
    expect(Object.fromEntries(counts)).toEqual({});
  });
});
