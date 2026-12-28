// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { Scale } from "@/feature/scale";
import { UncappedFeed } from "@/platform/notifications/testutil";
import { createScale } from "@/platform/scale/testutil";
import {
  createConsoleWrapper,
  fakePickedFile,
  getInputTable,
  interceptFilePicker,
  searchList,
} from "@/testutil";

const client = createTestClient();

const POINTS = [
  { preScaled: 0, scaled: 0 },
  { preScaled: 1, scaled: 5 },
];

/** Opens the fields of a new table scale, and returns the scale. */
const openTable = async (): Promise<scale.Scale> => {
  const s = await createScale(client, {
    curve: { type: "table", breakpoints: POINTS },
  });
  onTestFinished(async () => await client.scales.delete(s.key));
  const { wrapper } = await createConsoleWrapper({ client });
  render(
    <>
      <Scale.Settings />
      <UncappedFeed />
    </>,
    { wrapper },
  );
  await searchList(client, "Search scales", s.name, 1);
  fireEvent.click(screen.getByRole("option", { name: s.name }));
  await screen.findByRole("button", { name: "Load CSV" });
  return s;
};

const load = async (contents: string): Promise<void> => {
  const picker = interceptFilePicker();
  fireEvent.click(screen.getByRole("button", { name: "Load CSV" }));
  await waitFor(() => expect(picker.lastInput()).toBeDefined());
  picker.selectFiles([fakePickedFile("points.csv", contents)]);
};

const awaitPoints = async (key: scale.Key, points: [number, number][]) =>
  await waitFor(async () =>
    expect((await createTestClient().scales.retrieve(key)).curve).toEqual({
      type: "table",
      breakpoints: points.map(([preScaled, scaled]) => ({ preScaled, scaled })),
    }),
  );

afterEach(() => {
  vi.restoreAllMocks();
});

describe("LoadPoints", () => {
  it.each([
    ["with a heading", "volts,psi\n1,10\n2,20\n3,30\n"],
    ["with no heading", "1,10\n2,20\n3,30\n"],
    ["with quoted cells", '"volts","psi"\n"1","10"\n"2","20"\n"3","30"\n'],
    ["that is out of order", "volts,psi\n3,30\n1,10\n2,20\n"],
    ["with a column of text", "note,volts,psi\na,1,10\nb,2,20\nc,3,30\n"],
    ["with a longer column of text", "volts,psi,note\n1,10,a\n2,20,b\n3,30,c\n,,d\n"],
  ])("should save the points of a file %s", async (_, contents) => {
    const { key } = await openTable();
    await load(contents);
    await awaitPoints(key, [
      [1, 10],
      [2, 20],
      [3, 30],
    ]);
  });

  it("should take another column of the file", async () => {
    const { key } = await openTable();
    await load("volts,psi,bar\n1,10,100\n2,20,200\n");
    fireEvent.click(await screen.findByRole("button", { name: /^Values/ }));
    fireEvent.click(await screen.findByRole("option", { name: "bar" }));
    await awaitPoints(key, [
      [1, 100],
      [2, 200],
    ]);
  });

  it.each([
    [
      "a cell without its pair",
      "volts,psi\n1,10\n2,\n3,30\n",
      "psi has an empty cell where volts has not",
    ],
    ["one column", "volts\n1\n2\n", "points.csv needs two columns of numbers"],
  ])("should refuse a file with %s", async (_, contents, message) => {
    await openTable();
    await load(contents);
    expect(await screen.findByText(message)).toBeTruthy();
    expect(getInputTable("Points").rows).toHaveLength(POINTS.length);
  });
});
