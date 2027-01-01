// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type label,
  panel,
  type ranger,
  type resource,
  type Synnax,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import type { Locator } from "playwright";

import { capture, type fixtures } from "@/index";

const PANEL = "Operations";

// A range lists its labels in key order, so fixed keys hold the order on both themes.
const LABELS = {
  LOX: { key: "00000001-0000-4000-8000-000000000000", color: "#3B7DDB" },
  Nominal: { key: "00000002-0000-4000-8000-000000000000", color: "#10B061" },
  Anomaly: { key: "00000003-0000-4000-8000-000000000000", color: "#DC1360" },
};

/** A label of the stand's coldflow tests. */
export type TestLabel = keyof typeof LABELS;

/** The stand's earlier tests in the order the toolbar lists them, with their labels. */
const TESTS: ReadonlyArray<readonly [name: string, labels: TestLabel[]]> = [
  ["Coldflow 9", ["LOX", "Nominal"]],
  ["Coldflow 10", ["LOX", "Anomaly"]],
  ["Coldflow 11", ["LOX", "Nominal"]],
];

/** addLabels adds the test labels to the range. */
export const addLabels = async (
  range: ranger.Range,
  labels: TestLabel[],
): Promise<void> => await range.addLabel(...labels.map((l) => LABELS[l].key));

/**
 * labelTests creates the test labels and adds them to the stand's earlier tests.
 * @returns the tests in the order the toolbar lists them.
 */
export const labelTests = async (client: Synnax): Promise<ranger.Range[]> => {
  await client.labels.create(
    Object.entries(LABELS).map(([name, { key, color }]): label.New => ({
      name,
      key,
      color: { type: "fixed", value: color },
    })),
  );
  return await Promise.all(
    TESTS.map(async ([name, labels]) => {
      const range = await client.ranges.retrieve(name);
      await addLabels(range, labels);
      return range;
    }),
  );
};

/**
 * startColdflow opens the Operations panel of the TPC stand, sets it up for a still,
 * and starts a coldflow: the thermocouple table shows bare values, the Ox Coldflow Arc
 * replaces the idle fuel plot, and the operator takes control and starts the sequence.
 * Once the OX main valve opens, it marks the pressurization and the coldflow as ranges,
 * which the OX pressure plot draws as bands. The Console must be logged in to the
 * stand's project.
 */
export const startColdflow = async (
  session: capture.CaptureSession,
  world: fixtures.World,
  client: ReturnType<typeof fixtures.connect>,
): Promise<void> => {
  const { page } = session;
  const leaf = (text: string): Locator =>
    page.locator(".pluto-mosaic__leaf:visible").filter({ hasText: text }).first();
  // The hidden Automations panel stays mounted, so match visible nodes only.
  await session.click(page.getByText(PANEL, { exact: true }).first());
  const diagram = page.locator(".pluto-diagram:visible").first();
  await session.waitFor(diagram);
  await session.settle(1500);

  const table = leaf("Thermocouples").locator(".console-table").first();
  await capture.contextMenu(session, table, "Disable editing");
  session.endZoom();
  await session.settle(300);

  // Replace the idle fuel plot with the Arc sequence that runs the stand.
  const fuel = leaf("Fuel Pressures");
  await session.click(fuel.getByText("Fuel Pressures", { exact: true }).first());
  await capture.openToolbar(session, "arc");
  const arc = page
    .locator(".console-nav__drawer")
    .getByText("Ox Coldflow", { exact: true })
    .first();
  await session.waitFor(arc);
  await session.doubleClick(arc);
  await session.settle(1500);
  await capture.closeToolbar(session);
  await session.settle(500);
  const arcTab = page
    .locator(".console-mosaic .lyra-tabs__tab")
    .filter({ hasText: "Ox Coldflow" })
    .first();
  const bar = await fuel.locator(".lyra-tabs__selector").first().boundingBox();
  if (bar == null) throw new Error("the fuel plot's tab bar is not on screen");
  await session.drag(arcTab, { x: bar.x + bar.width * 0.5, y: bar.y + bar.height / 2 });
  await session.settle(1500);

  await session.click(page.getByText("Operator", { exact: true }).first());
  await session.settle(500);
  await session.click(capture.control(page, "circle"));
  await session.settle(800);
  const start = world.now();
  await session.click(diagram.getByRole("button", { name: "Start Sequence" }).first());
  await session.waitFor(() => world.logged.includes("OX MPV open"), 3600);
  const flowing = world.now();
  await client.ranges.create([
    {
      name: "Pressurization",
      color: { type: "fixed", value: "#3774D0" },
      timeRange: new TimeRange(start, flowing),
    },
    {
      name: "Coldflow",
      color: { type: "fixed", value: "#F5C400" },
      timeRange: new TimeRange(flowing, flowing.add(TimeSpan.seconds(30))),
    },
  ]);
};

/**
 * startSequence starts the Ox Coldflow sequence of the TPC stand, as the schematic's
 * Start Sequence button does, and waits until the OX main valve opens.
 */
export const startSequence = async (
  session: capture.CaptureSession,
  world: fixtures.World,
  client: ReturnType<typeof fixtures.connect>,
): Promise<void> => {
  const writer = await client.openWriter({
    start: TimeStamp.now(),
    channels: ["start_sim_cmd"],
  });
  await writer.write({ time: TimeStamp.now(), start_sim_cmd: 1 });
  await writer.close();
  await session.waitFor(() => world.logged.includes("OX MPV open"), 3600);
};

/** changes returns the times at which a valve on the stand changes state during tr. */
const changes = async (
  client: Synnax,
  tr: TimeRange,
  valve: string,
): Promise<TimeStamp[]> => {
  const name = `${valve}_state`;
  const frame = await client.read(tr, [name]);
  const times = Array.from(frame.time(name));
  const states = Array.from(frame.get(name));
  return states.flatMap((s, i) =>
    i > 0 && s !== states[i - 1] ? [new TimeStamp(times[i] as bigint)] : [],
  );
};

/**
 * createPhases saves the Pressurization, Flow, and Safing phases of a coldflow test
 * as its child ranges, from the valve states the stand recorded.
 */
export const createPhases = async (
  client: Synnax,
  test: ranger.Range,
): Promise<ranger.Range[]> => {
  const tr = test.timeRange;
  const [closed] = await changes(client, tr, "ox_vent");
  const [opened, shut] = await changes(client, tr, "ox_mpv");
  const phase = (
    name: string,
    color: string,
    start: TimeStamp,
    end: TimeStamp,
  ): ranger.New => ({
    name,
    color: { type: "fixed", value: color },
    timeRange: new TimeRange(start, end),
    parent: test.key,
  });
  return await client.ranges.create([
    phase("Pressurization", "#3774D0", closed, opened),
    phase("Flow", "#F5C400", opened, shut),
    phase("Safing", "#10B061", shut, tr.end),
  ]);
};

/** Layout rearranges the tabs of the TPC stand's Operations panel through the Core. */
export interface Layout {
  /** move puts tab `name` on the `location` edge of the leaf that holds `beside`. */
  move: (
    name: string,
    beside: string,
    location: panel.MoveTabPayload["location"],
  ) => Promise<void>;
  /** path returns the path of the leaf that holds tab `name`. */
  path: (name: string) => Promise<number>;
  /** resize sets the size of the split at path `split`, from 0 to 1. */
  resize: (split: number, size: number) => Promise<void>;
}

/** operationsLayout returns a {@link Layout} of the TPC stand's Operations panel. */
export const operationsLayout = async (
  client: ReturnType<typeof fixtures.connect>,
): Promise<Layout> => {
  const id = async (name: string): Promise<resource.ID> => {
    const found = await client.resources.search({
      searchTerm: name,
      types: ["panel", "lineplot", "schematic", "table", "log"],
    });
    const match = found.find((r) => r.name === name);
    if (match == null) throw new Error(`the TPC world has no "${name}"`);
    return match.id;
  };
  const { key } = await id(PANEL);
  const leaf = async (name: string): Promise<{ tab: string; path: number }> => {
    const { root } = await client.panels.retrieve(key);
    const tab = panel.findTabByResource(root, await id(name));
    const path = tab == null ? undefined : panel.tabLeafPath(root, tab.key);
    if (tab == null || path == null) throw new Error(`${PANEL} has no "${name}" tab`);
    return { tab: tab.key, path };
  };
  const dispatch = async (action: panel.Action): Promise<void> => {
    if (!(await client.panels.dispatch(key, action)))
      throw new Error(`the ${PANEL} panel is not cached`);
  };
  return {
    move: async (name, beside, location) => {
      const { tab } = await leaf(name);
      const { path } = await leaf(beside);
      await dispatch(panel.moveTab({ key: tab, targetLeaf: path, location }));
    },
    path: async (name) => (await leaf(name)).path,
    resize: async (split, size) => await dispatch(panel.resizeSplit({ split, size })),
  };
};

/**
 * openOperator opens the Operator schematic of the Operations panel, with its control
 * legend and the bottom toolbar hidden.
 */
export const openOperator = async (session: capture.CaptureSession): Promise<void> => {
  const { page } = session;
  const drawer = page
    .locator(".console-nav__drawer.lyra--visible.lyra--location-bottom")
    .first();
  // The legend switch shows only while editing, and taking control ends editing.
  await session.click(page.getByText(PANEL, { exact: true }).first());
  await session.waitFor(page.locator(".pluto-diagram:visible").first());
  await session.click(page.getByText("Operator", { exact: true }).first());
  await capture.selectToolbarTab(session, "Control");
  const legend = drawer.locator(".console-schematic__control input[type=checkbox]");
  await session.waitFor(legend.locator(".."));
  if (await legend.isChecked()) await legend.click({ force: true });
  await capture.hideBottomToolbar(session);
};

/** fitOperator fits the Operator schematic to its leaf once. */
export const fitOperator = async (session: capture.CaptureSession): Promise<void> => {
  const diagram = session.page.locator(".pluto-diagram:visible").first();
  await capture.control(diagram, "expand").click();
  await session.settle(300);
};

/**
 * stageOperator opens and fits the Operator schematic, starts the coldflow, aligns the
 * Thermocouples table to its top left, and releases control of the schematic.
 */
export const stageOperator = async (
  session: capture.CaptureSession,
  world: fixtures.World,
  client: ReturnType<typeof fixtures.connect>,
): Promise<void> => {
  const { page } = session;
  const diagram = page.locator(".pluto-diagram:visible").first();
  await openOperator(session);
  await capture.control(diagram, "edit-off").click();
  await fitOperator(session);
  await startColdflow(session, world, client);
  const table = page
    .locator(".pluto-mosaic__leaf:visible")
    .filter({ hasText: "Thermocouples" })
    .first()
    .locator(".console-table")
    .first();
  await capture.contextMenu(session, table, "Align table to top left");
  session.endZoom();
  // Released, the schematic's controls fade out instead of staying pinned.
  await capture.control(diagram, "circle").click();
};

/**
 * zoomPressures pauses the OX Pressures plot and zooms its time axis to the span from
 * `from`, a fraction of the axis, to now.
 */
export const zoomPressures = async (
  session: capture.CaptureSession,
  from: number,
): Promise<void> => {
  const plot = session.page
    .locator(".pluto-mosaic__leaf:visible")
    .filter({ hasText: "OX Pressures" })
    .first();
  await session.click(capture.control(plot, "pause"), { zoom: false });
  // A drag flatter than the zoom threshold zooms only the time axis. The axis runs from
  // the y axis to the plot's right padding.
  const box = await plot.boundingBox();
  if (box == null) throw new Error("the OX Pressures plot is not on screen");
  const start = box.x + 57;
  const end = box.x + box.width - 14;
  const y = box.y + box.height / 2;
  await session.drag(
    { x: start + (end - start) * from, y },
    { x: end, y },
    { zoom: false },
  );
};
