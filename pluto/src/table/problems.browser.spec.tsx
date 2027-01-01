// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  color as clientColor,
  connection,
  DataType,
  type table,
  task,
} from "@synnaxlabs/client";
import { createTestClient, requestsTo, spyOnSend } from "@synnaxlabs/client/testutil";
import { computed, renderThemed, withMotion } from "@synnaxlabs/lyra/styletest";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { color, id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act } from "@testing-library/react";
import { type ReactElement, Suspense } from "react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import * as z from "zod";

import type { aether } from "@/aether/aether";
import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { Cell } from "@/table/cells";
import { telem } from "@/telem/aether";
import { createControl, type Held, TestProvider } from "@/telem/control/parts/testutil";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { button } from "@/vis/button/aether";
import { fade } from "@/vis/fade/aether";
import { Problem } from "@/vis/problem";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};
const REASON = ".pluto-problem-reason";
const TIMEOUT = { timeout: 5000 };
// Keeps the one sample of a test source fresh, however slow the machine is.
const NEVER_STALE = TimeSpan.HOUR.nanoseconds;
const RED = color.construct("#ff0000");
/** The question of a table about the channels that it lost. */
const retrieveCalculationsZ = z.object({
  where: z.object({ output: z.object({ in: z.number().array() }) }),
});

type CellInput = z.input<typeof table.cellConfigZ>;

const createChannel = async (dataType = DataType.FLOAT32): Promise<channel.Channel> =>
  await client.channels.create({ name: `ch_${id.create()}`, dataType, virtual: true });

/** Creates a failed task that writes the channel. No rack, because its Driver stops. */
const createFailedTask = async (ch: channel.Channel): Promise<task.Task> => {
  const created = await client.tasks.create({
    name: `Sensors ${id.create()}`,
    type: "labjack_read",
    config: { channels: [{ type: "analog", key: "0", channel: ch.key, port: "AIN0" }] },
  });
  await client.statuses.set<task.StatusDetailsZodObject>({
    owner: task.resourceID(created.key),
    name: created.name,
    variant: "error",
    message: "Lost connection",
    details: { running: false, cmd: "", configHash: "" },
  });
  return created;
};

interface Options {
  /** What each channel reads. The others send nothing. */
  values?: Record<number, number>;
  fills?: Record<string, color.Color>;
  held?: Held[];
  /** The width of each column, in px. */
  size?: number;
  viewer?: typeof client;
  /** Whether the table gives the reasons for its problems. */
  explains?: boolean;
  /** Whether the channels stream from the Core, in place of values. */
  streams?: boolean;
}

/** Creates sources that stream from the Core, as the ones of the Console do. */
const createStreams = (): telem.Factory => {
  const feed = client.openFeed();
  onTestFinished(async () => await feed.close());
  return new telem.RemoteFactory({
    feed,
    channels: client.channels,
    timesWithData: async () => await Promise.resolve([]),
    now: () => TimeStamp.now(),
  });
};

/** Renders a table with one row, that holds a cell for each config. */
const setup = async (
  configs: Record<string, CellInput>,
  {
    values,
    fills = {},
    held = [],
    size = 200,
    viewer = client,
    explains = true,
    streams = false,
  }: Options = {},
) => {
  const project = await client.projects.create({ name: id.create() });
  const { key: tableKey } = await client.tables.create({
    project: project.key,
    name: "problems",
    rows: [
      {
        key: "row",
        size: 40,
        cells: Object.entries(configs).map(([key, config]) => ({
          key,
          config,
          fillColor:
            fills[key] == null
              ? undefined
              : clientColor.refZ.parse({ type: "fixed", value: fills[key] }),
        })),
      },
    ],
    columns: Object.keys(configs).map(() => ({ size })),
  });
  const control = createControl();
  const { factory, sources } = TelemTest.createChannels(values);
  const read: string[] = [];
  const counting: typeof factory = {
    type: factory.type,
    create: (spec) => {
      read.push(`${spec.type} ${String(spec.props.channel)}`);
      return factory.create(spec);
    },
  };
  const fadedValues = new Map<string, boolean>();
  class ValueProbe extends value.Value {
    override afterUpdate(ctx: aether.Context): void {
      super.afterUpdate(ctx);
      fadedValues.set(this.key, this.state.faded);
    }
  }
  const recorder = canvasTest.record();
  const Wrapper = await createAsyncSynnaxWrapper({
    client: viewer,
    connectionStatus: CONNECTED,
    additionalRegistry: {
      ...aetherTable.REGISTRY,
      [value.Value.TYPE]: ValueProbe,
      ...stringValue.REGISTRY,
      ...bandStrip.REGISTRY,
      ...stateIndicator.REGISTRY,
      ...setpoint.REGISTRY,
      ...button.REGISTRY,
      ...control.registry,
    },
    telemFactories: [streams ? createStreams() : counting],
    renderContext: recorder,
  });
  let causes: Problem.Cause[] = [];
  const Causes = (): null => {
    causes = Problem.useCauses();
    return null;
  };
  const Focus = ({ parts }: { parts: ReadonlySet<string> | null }): null => {
    Problem.useFocus(parts);
    return null;
  };
  const createTable = (editable: boolean): ReactElement => (
    <div style={{ width: 900, height: 300 }}>
      <Table.Suspended tableKey={tableKey}>
        <Table.Table visible centered={false} editable={editable} />
      </Table.Suspended>
    </div>
  );
  // The same element each time, so a new focus draws only what reads it.
  const drawn = createTable(false);
  const view = (focus: ReadonlySet<string> | null, editable = false): ReactElement => (
    <Wrapper>
      <Tooltip.Config delay={TimeSpan.ZERO}>
        <Tooltip.Overflow />
        <TestProvider>
          <Suspense>
            {explains ? (
              <Problem.Provider visible editable={editable}>
                {editable ? createTable(true) : drawn}
                <Causes />
                <Focus parts={focus} />
              </Problem.Provider>
            ) : (
              drawn
            )}
          </Suspense>
        </TestProvider>
      </Tooltip.Config>
    </Wrapper>
  );
  const { rerender } = await renderThemed(view(null));
  const cell = (key: string): HTMLElement => {
    const el = document.getElementById(key);
    assertDefined(el, `no cell ${key}`);
    return el;
  };
  await expect
    .poll(() => document.getElementById(Object.keys(configs)[0]))
    .toBeTruthy();
  await control.hold(...held);
  return {
    cell,
    content: (key: string): HTMLElement => {
      const el = cell(key).querySelector<HTMLElement>(".pluto-table__cell--content");
      assertDefined(el, `cell ${key} has no content`);
      return el;
    },
    causes: () => causes,
    waitForCauses: async (count: number) =>
      await expect.poll(() => causes.length, TIMEOUT).toBe(count),
    focus: async (...keys: string[]) =>
      await rerender(view(keys.length === 0 ? null : new Set(keys))),
    /** Starts an edit of the table. */
    edit: async () => await rerender(view(null, true)),
    /** Sends a sample from the given time, or from now. */
    send: async (channel: channel.Key, sample: number, end?: TimeStamp) => {
      await expect.poll(() => sources.has(channel)).toBe(true);
      const source = sources.get(channel);
      assertDefined(source);
      source.end = end;
      await act(async () => source.setValue(sample));
    },
    fadedValues,
    read,
    /** Lays out and draws the cells in view, as a frame of the render loop does. */
    draw: () => recorder.renderLast(aetherTable.Table.TYPE),
  };
};

const reasons = (): string[] =>
  [...document.querySelectorAll(REASON)].map((el) => el.textContent);

describe("problems of a table", () => {
  // The pointer can rest where a table mounts, from the spec before this one.
  beforeEach(async () => await userEvent.unhover(document.body));

  describe("the reason of a cell", () => {
    it("should show under the pointer, and only for a cell with a problem", async () => {
      const [lost, live] = [await createChannel(), await createChannel()];
      const writer = await createFailedTask(lost);
      // The one sample of the live cell stays fresh, however slow the pointer is.
      const stalenessTimeout = TimeSpan.HOUR.nanoseconds;
      const s = await setup(
        {
          lost: { variant: "readout", channel: lost.key },
          live: { variant: "readout", channel: live.key, stalenessTimeout },
          name: { variant: "text", value: "Pressure" },
        },
        { values: { [live.key]: 1 } },
      );
      await s.waitForCauses(1);
      expect(reasons()).toEqual([]);
      await userEvent.hover(s.cell("lost"));
      await expect.poll(reasons).toHaveLength(1);
      expect(reasons()[0]).toContain(writer.name);
      expect(reasons()[0]).toContain("Lost connection");
      for (const key of ["live", "name"]) {
        await userEvent.hover(s.cell(key));
        await expect.poll(reasons).toEqual([]);
        await userEvent.hover(s.cell("lost"));
        await expect.poll(reasons).toHaveLength(1);
      }
    });

    it("should name the input of a calculated channel", async () => {
      const source = await createChannel();
      await createFailedTask(source);
      const calculation = await client.calculations.create({
        name: `calc_${id.create()}`,
        expression: `return ${source.handle} * 2`,
      });
      const s = await setup({
        calculated: { variant: "readout", channel: calculation.output },
      });
      await s.waitForCauses(1);
      await userEvent.hover(s.cell("calculated"));
      await expect
        .poll(() => reasons()[0])
        .toContain(`is calculated from ${source.name}`);
    });

    it("should come to a cell that loses its data under the pointer", async () => {
      const { key: channel } = await createChannel();
      const s = await setup(
        { cell: { variant: "readout", channel, stalenessTimeout: NEVER_STALE } },
        { values: { [channel]: 1 } },
      );
      await userEvent.hover(s.cell("cell"));
      expect(reasons()).toEqual([]);
      // This sample goes stale a moment after it arrives.
      const almostStale = TimeSpan.HOUR.sub(TimeSpan.milliseconds(100));
      await s.send(channel, 1, TimeStamp.now().sub(almostStale));
      await expect.poll(reasons, TIMEOUT).toHaveLength(1);
      await s.send(channel, 2);
      await expect.poll(reasons, TIMEOUT).toEqual([]);
    });

    it("should not show while a person edits", async () => {
      const { key: channel } = await createChannel();
      const s = await setup({ lost: { variant: "readout", channel } });
      await s.waitForCauses(1);
      await userEvent.hover(s.cell("lost"));
      await expect.poll(reasons).toHaveLength(1);
      await s.edit();
      await expect.poll(reasons).toEqual([]);
    });

    it("should leave the control icon to its own tooltip", async () => {
      const [command, state] = [await createChannel(), await createChannel()];
      const s = await setup(
        {
          valve: {
            variant: "setpoint",
            commandChannel: command.key,
            stateChannel: state.key,
          },
        },
        {
          held: [{ channel: command.key, key: "purge", name: "Purge sequence" }],
          size: Cell.minWidthOf(Cell.defaultConfig("setpoint")),
        },
      );
      await s.waitForCauses(1);
      await userEvent.hover(s.cell("valve"), { position: { x: 5, y: 35 } });
      await expect.poll(reasons).toHaveLength(1);
      const icon = s.cell("valve").querySelector(".pluto-control-icon");
      assertDefined(icon);
      await userEvent.hover(icon);
      await expect.element(page.getByText(/^Purge sequence has control/)).toBeVisible();
      expect(reasons()).toEqual([]);
    });

    it("should stay away after a press, until the pointer comes back", async () => {
      const [command, state, lost] = await Promise.all(
        Array.from({ length: 3 }, async () => await createChannel()),
      );
      const writer = await createFailedTask(lost);
      const { key: enumeration } = await createEnumeration(client, [
        createEntry("Slow", 1),
      ]);
      const s = await setup(
        {
          mode: {
            variant: "select",
            commandChannel: command.key,
            stateChannel: state.key,
            enumeration,
          },
          name: { variant: "text", value: "Mode" },
          lost: { variant: "readout", channel: lost.key },
        },
        { size: Cell.MIN_WIDTHS.select },
      );
      await s.waitForCauses(2);
      await userEvent.hover(s.cell("mode"), { position: { x: 5, y: 35 } });
      await expect.poll(reasons).toHaveLength(1);
      await userEvent.click(s.cell("mode"), { position: { x: 5, y: 35 } });
      await expect.poll(reasons).toEqual([]);
      const seen: string[] = [];
      const observer = new MutationObserver(() => seen.push(...reasons()));
      observer.observe(document.body, { childList: true, subtree: true });
      onTestFinished(() => observer.disconnect());
      await userEvent.hover(s.cell("mode"), { position: { x: 8, y: 30 } });
      await userEvent.hover(s.cell("lost"));
      await expect.poll(reasons).toHaveLength(1);
      // Only the other cell gave a reason.
      expect(seen.every((reason) => reason.includes(writer.name))).toBe(true);
      await userEvent.hover(s.cell("name"));
      await expect.poll(reasons).toEqual([]);
      await userEvent.hover(s.cell("mode"), { position: { x: 5, y: 35 } });
      await expect.poll(reasons).toHaveLength(1);
    });

    it("should leave a cut name in a healthy cell its full text", async () => {
      const long = "Waiting for the oxidizer tank to reach its pressure";
      const [live, lost] = [await createChannel(), await createChannel()];
      const { key: enumeration } = await createEnumeration(client, [
        createEntry(long, 1),
      ]);
      const s = await setup(
        {
          name: {
            variant: "readout",
            channel: live.key,
            enumeration,
            stalenessTimeout: NEVER_STALE,
          },
          lost: { variant: "readout", channel: lost.key },
        },
        { values: { [live.key]: 1 }, size: 80 },
      );
      await s.waitForCauses(1);
      await userEvent.hover(page.getByText(long));
      await expect.poll(() => page.getByText(long).elements().length).toBe(2);
      expect(reasons()).toEqual([]);
    });
  });

  describe("focus", () => {
    const createCells = async (options: Pick<Options, "viewer"> = {}) => {
      const [a, b, c, command] = await Promise.all(
        Array.from({ length: 4 }, async () => await createChannel()),
      );
      const redline = {
        bands: [
          { key: "high", threshold: 5, color: RED, flashing: false, normal: false },
        ],
        smooth: false,
      };
      const stalenessTimeout = NEVER_STALE;
      return await setup(
        {
          a: { variant: "readout", channel: a.key, stalenessTimeout },
          b: {
            variant: "readout",
            channel: b.key,
            units: "psi",
            redline,
            stalenessTimeout,
          },
          valve: {
            variant: "switch",
            commandChannel: command.key,
            stateChannel: c.key,
            stalenessTimeout,
          },
          label: { variant: "text", value: "Pressure" },
        },
        {
          values: { [a.key]: 1, [b.key]: 1, [c.key]: 1 },
          fills: { b: RED },
          size: 160,
          ...options,
        },
      );
    };
    const KEYS = ["a", "b", "valve", "label"];
    const FADED = `saturate(${fade.SATURATION}) opacity(${fade.STRENGTH})`;

    it("should fade the readings and the controls outside it, and no label", async () => {
      const s = await createCells();
      await expect.poll(() => s.fadedValues.size).toBe(2);
      const looks = () => KEYS.map((key) => computed(s.content(key), "filter"));
      const fill = computed(s.cell("b"), "background-color");
      expect(looks()).toEqual(["none", "none", "none", "none"]);
      await s.focus("a");
      // The canvas draws with the same opacity and saturation.
      await expect.poll(looks).toEqual(["none", FADED, FADED, "none"]);
      await expect
        .poll(() => [...s.fadedValues.values()].sort())
        .toEqual([false, true]);
      expect(computed(s.cell("b"), "opacity")).toBe("1");
      expect(computed(s.cell("b"), "background-color")).toBe(fill);
      await s.focus();
      await expect.poll(looks).toEqual(["none", "none", "none", "none"]);
      await expect.poll(() => [...s.fadedValues.values()]).toEqual([false, false]);
    });

    it("should ease both ways", async () => {
      const s = await createCells();
      const motionOf = (key: string): string =>
        withMotion(() => computed(s.content(key), "transition"));
      const live = motionOf("b");
      expect(live).toMatch(/^filter 0.16s/);
      await s.focus("a");
      expect(motionOf("b")).toBe(live);
      // The canvas draws all of this cell.
      expect(motionOf("a")).not.toContain("filter");
    });

    it("should draw only the cells that change", async () => {
      const contents = (["readout", "switch", "text"] as const).map((variant) =>
        vi.spyOn(Cell.REGISTRY[variant], "Content"),
      );
      const draws = () => contents.flatMap((spy) => spy.mock.calls);
      // Waits until no cell draws from one poll to the next.
      const settle = async (): Promise<void> => {
        let last = -1;
        const isSettled = (): boolean => {
          const previous = last;
          last = draws().length;
          return last === previous;
        };
        await expect.poll(isSettled, TIMEOUT).toBe(true);
      };
      const viewer = createTestClient();
      const s = await createCells({ viewer });
      await expect.poll(() => s.fadedValues.size).toBe(2);
      // A color that another spec file saves draws each cell that can take its color.
      // With the client closed, no such change comes from the Core.
      await viewer.close();
      await settle();
      const drawnFor = async (...keys: string[]): Promise<string[]> => {
        for (const spy of contents) spy.mockClear();
        await s.focus(...keys);
        await settle();
        return [...new Set(draws().map(([{ cellKey }]) => cellKey))].sort();
      };
      expect(await drawnFor("a")).toEqual(["b"]);
      expect(await drawnFor("a", "b")).toEqual(["b"]);
      expect(await drawnFor("b", "a")).toEqual([]);
    });
  });

  it("should read each channel as often as a table that gives no reasons", async () => {
    const channels = await Promise.all(
      Array.from({ length: 6 }, async () => await createChannel()),
    );
    const [number, name, on, pressure, mode, command] = channels.map(({ key }) => key);
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Open", 1),
    ]);
    const cells: Record<string, CellInput> = {
      number: { variant: "readout", channel: number },
      name: { variant: "readout", channel: name, enumeration },
      on: { variant: "switch", stateChannel: on, commandChannel: command },
      pressure: {
        variant: "setpoint",
        stateChannel: pressure,
        commandChannel: command,
      },
      mode: {
        variant: "select",
        stateChannel: mode,
        commandChannel: command,
        enumeration,
      },
    };
    const size = Cell.minWidthOf(Cell.defaultConfig("setpoint"));
    const plain = await setup(cells, { explains: false, size });
    const explained = await setup(cells, { size });
    // The causes name a cell only after it started its reads. The plain table mounted
    // before, so its reads are complete too.
    await expect.poll(() => explained.causes()[0]?.parts, TIMEOUT).toHaveLength(5);
    expect(plain.read.length).toBeGreaterThan(5);
    expect(explained.read.toSorted()).toEqual(plain.read.toSorted());
  });

  it("should say nothing about a cell out of view whose data arrives", async () => {
    const [{ key: channel }, silent] = [await createChannel(), await createChannel()];
    const writer = await client.openWriter({
      start: TimeStamp.now(),
      channels: [channel],
    });
    const interval = setInterval(() => void writer.write({ [channel]: 1 }), 100);
    onTestFinished(async () => {
      clearInterval(interval);
      await writer.close();
    });
    // The table is 900 px wide, so the last cell starts past its edge.
    const s = await setup(
      {
        shown: { variant: "readout", channel },
        silent: { variant: "readout", channel: silent.key },
        past: { variant: "readout", channel },
      },
      { streams: true, size: 450 },
    );
    const lost = () => {
      s.draw();
      return s.causes().flatMap(({ parts }) => parts.map(({ key }) => key));
    };
    await expect.poll(lost, TIMEOUT).toEqual(["silent"]);
  });

  it("should ask nothing and show nothing while each cell has good data", async () => {
    const [a, b, silent] = await Promise.all(
      Array.from({ length: 3 }, async () => await createChannel()),
    );
    const viewer = createTestClient();
    await viewer.connect();
    const send = spyOnSend(viewer);
    const good = await setup(
      Object.fromEntries(
        [a, b].map(({ key }) => [
          String(key),
          { variant: "readout", channel: key, stalenessTimeout: NEVER_STALE },
        ]),
      ),
      { viewer, values: { [a.key]: 1, [b.key]: 1 } },
    );
    // The good table mounted first, so its time to ask ended before this one's did.
    const lost = await setup(
      { silent: { variant: "readout", channel: silent.key } },
      { viewer },
    );
    await lost.waitForCauses(1);
    expect(good.causes()).toEqual([]);
    // A table first asks for the calculations of its lost channels. Task reads do not
    // count: the client reads each unknown task that another spec file renames.
    const asked = requestsTo(send, "/calculation/retrieve").flatMap(
      (req) => retrieveCalculationsZ.safeParse(req).data?.where.output.in ?? [],
    );
    expect(new Set(asked)).toEqual(new Set([silent.key]));
  });
});
