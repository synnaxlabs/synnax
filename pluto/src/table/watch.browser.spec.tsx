// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, connection, DataType, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act } from "@testing-library/react";
import { type ReactElement, Suspense } from "react";
import { describe, expect, it, onTestFinished } from "vitest";
import type { z } from "zod";

import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { Synnax } from "@/synnax";
import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { telem } from "@/telem/aether";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { Problem } from "@/vis/problem";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const client = createTestClient();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};
const TIMEOUT = { timeout: 8000 };
const NEVER_STALE = TimeSpan.HOUR.nanoseconds;
const HEIGHT = 40;
const COLUMNS = 10;
// Past the size up to which every cell of a table is on the page.
const LARGE = 260;
const FAR = 200;

type CellInput = z.input<typeof table.cellConfigZ>;

const createChannel = async (dataType = DataType.FLOAT32): Promise<channel.Key> => {
  const ch = await client.channels.create({
    name: `ch_${id.create()}`,
    dataType,
    virtual: true,
  });
  return ch.key;
};

const createReadout = (
  ch: channel.Key,
  rest: Partial<z.input<typeof table.readoutCellConfigZ>> = {},
): CellInput => ({
  variant: "readout",
  channel: ch,
  stalenessTimeout: NEVER_STALE,
  ...rest,
});

/** Where the cells of a spec are. A small table has all of its cells on the page. */
type Place = "a small table" | "view" | "a far row";
const PLACES: Place[] = ["a small table", "view", "a far row"];

interface Options {
  values?: Record<number, number>;
  texts?: Record<number, string>;
  editable?: boolean;
  /** The cells that show as one, with its content in the first. */
  merged?: string[];
  /** Whether the channels stream from the Core, in place of values. */
  streams?: boolean;
}

interface ShownState {
  status: connection.Status;
  editable: boolean;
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

/** Renders a table with a cell for each config, one below the other. */
const setup = async (
  place: Place,
  configs: Record<string, CellInput>,
  { values, texts, editable = false, merged = [], streams = false }: Options = {},
) => {
  const project = await client.projects.create({ name: id.create() });
  const keys = Object.keys(configs);
  const start = place === "a far row" ? FAR : 0;
  const count = place === "a small table" ? keys.length : LARGE;
  const { key: tableKey } = await client.tables.create({
    project: project.key,
    name: "watch",
    rows: Array.from({ length: count }, (_, y) => ({
      key: `r${y}`,
      size: HEIGHT,
      cells: Array.from({ length: COLUMNS }, (_, x) => {
        const key = x === 0 ? keys[y - start] : undefined;
        if (key == null) return { key: `c${x}-${y}`, config: { variant: "text" } };
        const merge = merged.includes(key) ? "merged" : undefined;
        return { key, config: configs[key], merge };
      }),
    })),
    columns: Array.from({ length: COLUMNS }, () => ({ size: 80 })),
  });
  const { factory, sources } = TelemTest.createChannels(values, texts);
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...aetherTable.REGISTRY,
      ...readout.REGISTRY,
      ...bandStrip.REGISTRY,
      ...stateIndicator.REGISTRY,
    },
    telemFactories: [streams ? createStreams() : factory],
    controlled: true,
    renderContext: canvasTest.record(),
  });
  let causes: Problem.Cause[] = [];
  // Each answer that a person saw.
  const seen: Problem.Cause[][] = [];
  const Causes = (): null => {
    const next = Problem.useCauses();
    if (next !== causes) seen.push(next);
    causes = next;
    return null;
  };
  let shown: ShownState = { status: CONNECTED, editable };
  const view = (): ReactElement => (
    <Wrapper>
      <Synnax.TestProvider client={client} status={shown.status}>
        <Suspense>
          <Problem.Provider visible editable={shown.editable}>
            <div style={{ width: 600, height: 400 }}>
              <Table.Suspended tableKey={tableKey}>
                <Table.Table visible centered={false} editable={shown.editable} />
              </Table.Suspended>
            </div>
            <Causes />
          </Problem.Provider>
        </Suspense>
      </Synnax.TestProvider>
    </Wrapper>
  );
  const { rerender } = await renderThemed(view());
  await expect.poll(() => document.querySelector("td"), TIMEOUT).not.toBeNull();
  // The cells of each cause, by its message.
  const problems = (): Record<string, string[]> =>
    Object.fromEntries(
      causes.map(({ message, parts }) => [message, parts.map((p) => p.key).sort()]),
    );
  return {
    tableKey,
    problems,
    seen,
    expectProblems: async (expected: Record<string, string[]>) =>
      await expect.poll(problems, TIMEOUT).toEqual(expected),
    show: async (next: Partial<ShownState>) => {
      shown = { ...shown, ...next };
      await rerender(view());
    },
    scrollTo: (row: number) => {
      const el = document.querySelector(".pluto-table-surface__scroll");
      assertDefined(el);
      el.scrollTo(0, row * HEIGHT);
    },
    /** Sends a sample from the given time, or from now. */
    send: async (ch: channel.Key, sample: number, end?: TimeStamp) => {
      await expect.poll(() => sources.has(ch)).toBe(true);
      const source = sources.get(ch);
      assertDefined(source);
      source.end = end;
      await act(async () => source.setValue(sample));
    },
  };
};

const has = (key: string): boolean => document.getElementById(key) != null;

// Longer than a first sample gets to arrive, and than the causes wait to change.
const settle = async (): Promise<void> =>
  await new Promise((resolve) => setTimeout(resolve, 1600));

const ago = (span: TimeSpan): TimeStamp => TimeStamp.now().sub(span);

describe("Table watch", () => {
  describe.each(PLACES)("with the cells in %s", (place) => {
    it("should give each cell its problem", async () => {
      const [fine, silent, old, state, text, gone] = await Promise.all([
        createChannel(),
        createChannel(),
        createChannel(),
        createChannel(DataType.UINT8),
        createChannel(DataType.STRING),
        createChannel(),
      ]);
      const { key: enumeration } = await createEnumeration(client, [
        createEntry("Open", 1),
      ]);
      const s = await setup(
        place,
        {
          fine: createReadout(fine),
          silent: createReadout(silent),
          silentAverage: createReadout(silent, { rollingAverage: 5 }),
          old: createReadout(old),
          unknown: createReadout(state, { enumeration }),
          number: createReadout(state),
          text: createReadout(text, { enumeration }),
          gone: createReadout(gone),
          empty: createReadout(0),
        },
        { values: { [fine]: 1, [state]: 7, [gone]: 1 }, texts: { [text]: "Armed" } },
      );
      await s.send(old, 1, ago(TimeSpan.hours(2)));
      await client.channels.delete(gone);
      await s.expectProblems({
        // Channels that no task writes share one cause, which one stale one names.
        "No new data": ["old", "silent", "silentAverage"],
        "Unknown value": ["unknown"],
        "Deleted channel": ["gone"],
      });
    });

    it("should count each sample that names no entry as unknown", async () => {
      const [nan, number, silent] = await Promise.all([
        createChannel(),
        createChannel(DataType.UINT8),
        createChannel(),
      ]);
      const [named, empty] = await Promise.all([
        createEnumeration(client, [createEntry("Open", 1)]),
        createEnumeration(client, []),
      ]);
      const s = await setup(
        place,
        {
          nan: createReadout(nan, { enumeration: named.key }),
          noEntries: createReadout(number, { enumeration: empty.key }),
          open: createReadout(number, { enumeration: named.key }),
          silent: createReadout(silent, { enumeration: empty.key }),
        },
        { values: { [nan]: 1, [number]: 1 } },
      );
      await s.send(nan, NaN);
      await s.expectProblems({
        "Unknown value": ["nan", "noEntries"],
        "No data yet": ["silent"],
      });
      await s.send(nan, 1);
      await s.expectProblems({
        "Unknown value": ["noEntries"],
        "No data yet": ["silent"],
      });
    });

    it("should use the stale timeout of each cell, until new data", async () => {
      const ch = await createChannel();
      const s = await setup(
        place,
        {
          short: createReadout(ch, {
            stalenessTimeout: TimeSpan.minutes(1).nanoseconds,
          }),
          long: createReadout(ch),
        },
        { values: { [ch]: 1 } },
      );
      await s.send(ch, 2, ago(TimeSpan.minutes(2)));
      await s.expectProblems({ "No new data": ["short"] });
      await s.send(ch, 3, ago(TimeSpan.hours(2)));
      await s.expectProblems({ "No new data": ["long", "short"] });
      await s.send(ch, 4);
      await s.expectProblems({});
    });

    it("should follow a change of the channel of a cell", async () => {
      const [fine, silent] = [await createChannel(), await createChannel()];
      const s = await setup(
        place,
        { a: createReadout(silent), b: createReadout(silent) },
        { values: { [fine]: 1 } },
      );
      await s.expectProblems({ "No data yet": ["a", "b"] });
      const change = async (key: string, ch: channel.Key) =>
        await client.tables.dispatch(s.tableKey, [
          table.setCell({ cell: { key, config: createReadout(ch) } }),
        ]);
      await change("a", fine);
      await s.expectProblems({ "No data yet": ["b"] });
      await change("a", silent);
      await s.expectProblems({ "No data yet": ["a", "b"] });
    });

    it("should count a cell the same when its text style changes", async () => {
      const [fine, silent] = [await createChannel(), await createChannel()];
      const { key } = await client.textStyles.create({
        name: id.create(),
        size: 23,
        weight: 600,
      });
      const style = { textStyle: { type: "named" as const, key } };
      const s = await setup(
        place,
        {
          fine: createReadout(fine, style),
          a: createReadout(silent, style),
          b: createReadout(silent),
        },
        { values: { [fine]: 1 } },
      );
      await s.expectProblems({ "No data yet": ["a", "b"] });
      s.seen.length = 0;
      await client.tables.dispatch(s.tableKey, [
        table.setCell({ cell: { key: "a", config: createReadout(silent) } }),
        table.setCell({ cell: { key: "b", config: createReadout(silent, style) } }),
      ]);
      await settle();
      expect(s.seen).toEqual([]);
    });

    it("should blame a lost connection, and clear when it is back", async () => {
      const [a, b] = [await createChannel(), await createChannel()];
      const s = await setup(
        place,
        { a: createReadout(a), b: createReadout(b) },
        { values: { [a]: 1, [b]: 1 } },
      );
      await s.show({ status: connection.DEFAULT_STATUS });
      for (const ch of [a, b]) await s.send(ch, 2, ago(TimeSpan.hours(2)));
      await s.expectProblems({ [connection.DEFAULT_STATUS.message]: ["a", "b"] });
      await s.show({ status: CONNECTED });
      for (const ch of [a, b]) await s.send(ch, 3);
      await s.expectProblems({});
    });

    it("should count again after an edit", async () => {
      const silent = await createChannel();
      const s = await setup(place, {
        a: createReadout(silent),
        b: createReadout(silent),
      });
      const lost = { "No data yet": ["a", "b"] };
      await s.expectProblems(lost);
      await s.show({ editable: true });
      await s.expectProblems({});
      await s.show({ editable: false });
      await s.expectProblems(lost);
    });
  });

  it("should count the same while cells scroll in and out", async () => {
    const [fine, silent] = [await createChannel(), await createChannel()];
    const s = await setup(
      "view",
      { fine: createReadout(fine), a: createReadout(silent), b: createReadout(silent) },
      { values: { [fine]: 1 } },
    );
    await s.expectProblems({ "No data yet": ["a", "b"] });
    s.seen.length = 0;
    for (const row of [FAR, 0, FAR]) {
      s.scrollTo(row);
      await expect.poll(() => has("a"), TIMEOUT).toBe(row === 0);
      await settle();
    }
    expect(s.seen).toEqual([]);
  });

  it("should count a merged cell the same while only its end is in view", async () => {
    const silent = await createChannel();
    const merged = Array.from({ length: 20 }, (_, i) => `m${i}`);
    const configs = merged.map((key, i): [string, CellInput] => [
      key,
      i === 0 ? createReadout(silent) : { variant: "text" },
    ]);
    const s = await setup("view", Object.fromEntries(configs), { merged });
    await s.expectProblems({ "No data yet": ["m0"] });
    s.seen.length = 0;
    for (const row of [15, FAR, 15, 0]) {
      s.scrollTo(row);
      await expect.poll(() => has("m0"), TIMEOUT).toBe(row !== FAR);
      await settle();
    }
    expect(s.seen).toEqual([]);
  });

  it("should show the newest value of a cell that scrolls into view", async () => {
    const ch = await createChannel(DataType.UINT8);
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Closed", 0),
      createEntry("Open", 1),
    ]);
    const writer = await client.openWriter({ start: TimeStamp.now(), channels: [ch] });
    onTestFinished(async () => await writer.close());
    const s = await setup(
      "view",
      { valve: createReadout(ch, { enumeration }) },
      { streams: true },
    );
    const text = () => document.getElementById("valve")?.textContent;
    await expect
      .poll(async () => {
        await writer.write({ [ch]: 0 });
        return text();
      }, TIMEOUT)
      .toBe("Closed");
    s.scrollTo(FAR);
    await expect.poll(() => has("valve"), TIMEOUT).toBe(false);
    // The Core keeps no sample of a virtual channel, so only the watch has this one.
    await writer.write({ [ch]: 1 });
    await settle();
    const texts = new Set<string | undefined>();
    const observer = new MutationObserver(() => texts.add(text()));
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    onTestFinished(() => observer.disconnect());
    s.scrollTo(0);
    await expect.poll(text, TIMEOUT).toBe("Open");
    expect(texts).not.toContain("Closed");
  });
});
