// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  type project,
  type reference,
  table,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { DataType, uuid } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";
import type { z } from "zod";

import { Clipboard } from "@/clipboard";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const cellsZ: z.ZodType<table.CellConfig[]> = table.cellConfigZ.array();

const readout = (
  config: Partial<z.input<typeof table.readoutCellConfigZ>>,
): table.CellConfig => table.cellConfigZ.parse({ variant: "readout", ...config });

const uniqueName = (prefix: string) =>
  `${prefix}_${uuid.create().replaceAll("-", "_")}`;

describe("useFit", () => {
  let clusterKey: string;
  let project: project.Key;
  let elsewhere: project.Key;

  beforeAll(async () => {
    ({ clusterKey } = (await client.connect()).details);
    const names = [uniqueName("here"), uniqueName("elsewhere")];
    const made = await client.projects.create(names.map((name) => ({ name })));
    [project, elsewhere] = made.map(({ key }) => key);
  });

  const createChannels = async (count: number, project: project.Key) =>
    await client.channels.create(
      Array.from({ length: count }, () => ({
        name: uniqueName("channel"),
        dataType: DataType.UINT8,
        virtual: true,
        project,
      })),
    );

  const paste = async (
    value: table.CellConfig[],
    carried: Partial<reference.Carried> = { clusterKey },
  ) => {
    const { result } = renderHook(
      () => ({ fit: Clipboard.useFit(), shown: Status.useNotifications() }),
      { wrapper: await createAsyncSynnaxWrapper({ client }) },
    );
    let cells: table.CellConfig[] = [];
    await act(async () => {
      cells = await result.current.fit({ schema: cellsZ, value, project, carried });
    });
    return { cells, statuses: result.current.shown.statuses };
  };

  it("should show nothing when each link stays", async () => {
    const [{ key }] = await createChannels(1, project);
    const cells = [readout({ channel: key })];
    expect(await paste(cells)).toEqual({ cells, statuses: [] });
  });

  it("should name the one record that is left out", async () => {
    const [{ key, name }] = await createChannels(1, elsewhere);
    const { cells, statuses } = await paste([readout({ channel: key })]);
    expect(cells).toEqual([readout({})]);
    expect(statuses).toMatchObject([
      {
        variant: "warning",
        message: "Pasted without 1 channel",
        description:
          `\`${name}\` belongs to another project or Core. ` +
          "Set a new one on the pasted items.",
      },
    ]);
  });

  it("should name the records of each type in one warning", async () => {
    const [a, b] = await createChannels(2, elsewhere);
    const states = await client.enumerations.create({
      name: uniqueName("states"),
      entries: [],
      project: elsewhere,
    });
    const { statuses } = await paste([
      readout({ channel: a.key }),
      readout({ channel: b.key, enumeration: states.key }),
      readout({ channel: a.key }),
    ]);
    expect(statuses).toMatchObject([
      {
        message: "Pasted without 2 channels and 1 enumeration",
        description:
          `\`${a.name}\`, \`${b.name}\`, and \`${states.name}\` belong to another ` +
          "project or Core. Set new ones on the pasted items.",
      },
    ]);
  });

  it("should count the records after the first five names", async () => {
    const channels = await createChannels(7, elsewhere);
    const { statuses } = await paste(
      channels.map(({ key }) => readout({ channel: key })),
    );
    const names = channels.slice(0, 5).map(({ name }) => `\`${name}\``);
    expect(statuses).toMatchObject([
      {
        message: "Pasted without 7 channels",
        description:
          `${names.join(", ")}, and 2 more belong to another project or Core. ` +
          "Set new ones on the pasted items.",
      },
    ]);
  });

  it.each([
    { count: 1, text: "It belongs to another project or Core. Set a new one" },
    { count: 2, text: "They belong to another project or Core. Set new ones" },
  ])("should warn of $count from a copy with no names", async ({ count, text }) => {
    const channels = await createChannels(count, project);
    const cells = channels.map(({ key }) => readout({ channel: key }));
    const { statuses } = await paste(cells, {});
    expect(statuses).toMatchObject([{ description: `${text} on the pasted items.` }]);
  });

  it("should refuse to paste with no Core", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client: null });
    const { result } = renderHook(Clipboard.useFit, { wrapper });
    await expect(
      result.current({ schema: cellsZ, value: [], carried: {} }),
    ).rejects.toThrow(DisconnectedError);
  });
});
