// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  type channel,
  DataType,
  framer,
  type Synnax,
  type table,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { box, id, TimeSpan, xy } from "@synnaxlabs/x";
import { act, render, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { TestCell } from "@/table/cells/testutil";
import { createControl, TestProvider } from "@/telem/control/parts/testutil";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { button } from "@/vis/button/aether";
import { Problem } from "@/vis/problem";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const client = createTestClient();

type Config = Partial<table.CellConfig> & Pick<table.CellConfig, "variant">;

const STALENESS = { stalenessTimeout: TimeSpan.SECOND.nanoseconds };
const TIMEOUT = { timeout: 5000 };

const createChannel = async (dataType = DataType.FLOAT32): Promise<channel.Key> =>
  (
    await client.channels.create({
      name: `cell_${id.create()}`,
      dataType,
      virtual: true,
    })
  ).key;

const createNames = async (): Promise<string> =>
  (await createEnumeration(client, [createEntry("Open", 1)])).key;

interface ViewProps {
  config: Config;
  width?: number;
}

/** Renders one cell, and keeps each report that it gives the table, in order. */
const setup = async (initial: ViewProps, viewer: Synnax = client) => {
  const { factory, sources, textSources } = TelemTest.createChannels();
  const seen: (Problem.Report | undefined)[] = [];
  const Reader = (): null => {
    seen.push(Problem.useReports().get("c1"));
    return null;
  };
  const Wrapper = await createAsyncSynnaxWrapper({
    client: viewer,
    additionalRegistry: {
      ...value.REGISTRY,
      ...stringValue.REGISTRY,
      ...bandStrip.REGISTRY,
      ...stateIndicator.REGISTRY,
      ...setpoint.REGISTRY,
      ...button.REGISTRY,
      ...createControl().registry,
    },
    telemFactories: [factory],
    renderContext: canvasTest.record(),
  });
  const View = ({ config, width = 260 }: ViewProps): ReactElement => (
    <TestProvider>
      <Problem.Provider visible editable={false}>
        <table>
          <tbody>
            <tr>
              <TestCell config={config} box={box.construct(xy.ZERO, width, 36)} />
            </tr>
          </tbody>
        </table>
        <Reader />
      </Problem.Provider>
    </TestProvider>
  );
  const { rerender, queryByRole } = render(<View {...initial} />, { wrapper: Wrapper });
  return {
    seen,
    show: (props: ViewProps) => rerender(<View {...props} />),
    hasClock: () => queryByRole("img", { name: "Stale" }) != null,
    send: async (channel: channel.Key, sample: number | string) => {
      const all = typeof sample === "string" ? textSources : sources;
      await waitFor(() => expect(all.has(channel)).toBe(true));
      await act(async () => {
        if (typeof sample === "string") textSources.get(channel)?.setValue(sample);
        else sources.get(channel)?.setValue(sample);
      });
    },
    /** Waits until the cell reports exactly these problems, or none for null. */
    expectReport: async (report: Partial<Problem.Report> | null) =>
      await waitFor(
        () =>
          expect(seen.at(-1)).toEqual(
            report == null
              ? undefined
              : {
                  name: "",
                  stale: [],
                  missing: [],
                  unmatched: [],
                  unreadable: [],
                  deleted: [],
                  ...report,
                },
          ),
        TIMEOUT,
      ),
  };
};

interface Kind {
  dataType?: DataType;
  sample?: number | string;
  config: (channel: channel.Key) => Config | Promise<Config>;
}

const withCommand = async (config: Config, stateChannel: channel.Key) =>
  ({ ...config, stateChannel, commandChannel: await createChannel() }) as Config;

const KINDS: Record<string, Kind> = {
  "a number": { config: (channel) => ({ variant: "readout", channel }) },
  text: {
    dataType: DataType.STRING,
    sample: "Hold",
    config: (channel) => ({ variant: "readout", channel }),
  },
  "a name": {
    config: async (channel) => ({
      variant: "readout",
      channel,
      enumeration: await createNames(),
    }),
  },
  "a button": { config: (ch) => withCommand({ variant: "button" }, ch) },
  "a button with names": {
    config: async (ch) =>
      await withCommand({ variant: "button", enumeration: await createNames() }, ch),
  },
  "a switch": { config: (ch) => withCommand({ variant: "switch" }, ch) },
  "a setpoint": { config: (ch) => withCommand({ variant: "setpoint" }, ch) },
  "a select": {
    config: async (ch) =>
      await withCommand({ variant: "select", enumeration: await createNames() }, ch),
  },
};
const NAMES = Object.keys(KINDS);

const create = async (name: string) => {
  const { dataType, sample = 1, config } = KINDS[name];
  const channel = await createChannel(dataType);
  return { channel, sample, config: { ...(await config(channel)), ...STALENESS } };
};

/**
 * Renders another cell until it reports that it waits for its first sample. It starts
 * after the cell of the spec, which has then reported each problem that it has.
 */
const awaitLaterReport = async (): Promise<void> => {
  const { channel, config } = await create("a number");
  const s = await setup({ config });
  await s.expectReport({ missing: [channel] });
};

describe("problems of a cell", () => {
  it.each(NAMES)(
    "should report %s that waits for its first sample, and one that stops",
    async (name) => {
      const { channel, sample, config } = await create(name);
      const s = await setup({ config });
      await s.expectReport({ missing: [channel] });
      expect(s.hasClock()).toBe(false);
      await s.send(channel, sample);
      await s.expectReport(null);
      await s.expectReport({ stale: [channel] });
      expect(s.hasClock()).toBe(true);
    },
  );

  it.each(NAMES)("should report only the deleted channel of %s", async (name) => {
    const { channel, config } = await create(name);
    await client.channels.delete(channel);
    const s = await setup({ config });
    await s.expectReport({ deleted: [channel] });
    expect(s.seen.every((r) => r == null || r.deleted.length > 0)).toBe(true);
  });

  it("should report the deleted command of a button", async () => {
    const commandChannel = await createChannel();
    await client.channels.delete(commandChannel);
    const s = await setup({ config: { variant: "button", commandChannel } });
    await s.expectReport({ deleted: [commandChannel] });
  });

  it.each(["a name", "a button with names", "a switch", "a select"])(
    "should report a value of %s that names no state",
    async (name) => {
      const { channel, config } = await create(name);
      const stalenessTimeout = TimeSpan.MINUTE.nanoseconds;
      const s = await setup({ config: { ...config, stalenessTimeout } as Config });
      await s.send(channel, 7);
      await s.expectReport({ unmatched: [channel] });
      await s.send(channel, 1);
      await s.expectReport(null);
      await s.send(channel, 7);
      await s.expectReport({ unmatched: [channel] });
      expect(s.seen.every((r) => r == null || r.missing.length === 0)).toBe(true);
    },
  );

  it("should report a channel that the user cannot read as only that", async () => {
    const viewer = await createTestClientWithPolicy(client, {
      name: id.create(),
      objects: [
        framer.TYPE_RESOURCE_ID,
        user.TYPE_RESOURCE_ID,
        access.role.TYPE_RESOURCE_ID,
        access.policy.TYPE_RESOURCE_ID,
      ],
      actions: ["retrieve"],
    });
    const { channel, config } = await create("a number");
    const s = await setup({ config }, viewer);
    await s.expectReport({ unreadable: [channel] });
    expect(s.seen.every((r) => r == null || r.missing.length === 0)).toBe(true);
  });

  it("should report nothing with no channel, and no more after a new one", async () => {
    const { channel, config } = await create("a number");
    const deleted = await createChannel();
    await client.channels.delete(deleted);
    const s = await setup({ config: { ...config, channel: deleted } as Config });
    await s.expectReport({ deleted: [deleted] });
    s.show({ config });
    await s.send(channel, 1);
    await s.expectReport(null);
    const { length } = s.seen;
    s.show({ config: { ...config, channel: 0 } as Config });
    await awaitLaterReport();
    expect(s.seen.slice(length).every((r) => r == null)).toBe(true);
  });

  it.each(["a setpoint", "a select"])(
    "should report %s only while it has room to show its state",
    async (name) => {
      const { channel, config } = await create(name);
      const s = await setup({ config, width: 100 });
      await awaitLaterReport();
      expect(s.seen.every((r) => r == null)).toBe(true);
      s.show({ config, width: 260 });
      await s.expectReport({ missing: [channel] });
      s.show({ config, width: 100 });
      await s.expectReport(null);
    },
  );
});
