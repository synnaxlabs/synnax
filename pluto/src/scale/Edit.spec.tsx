// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, Suspense } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Scale } from "@/scale";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const createScale = async (extra: Partial<scale.New> = {}): Promise<scale.Key> => {
  const { key } = await client.scales.create({
    name: `scale-${id.create()}`,
    inputUnit: "V",
    outputUnit: "psi",
    curve: {
      type: "map",
      preScaled: { lower: 0.5, upper: 4.5 },
      scaled: { lower: 0, upper: 500 },
    },
    ...extra,
  });
  return key;
};

const stored = async (key: scale.Key): Promise<scale.Scale> =>
  await createTestClient().scales.retrieve(key);

const input = (label: string): HTMLInputElement => screen.getByLabelText(label);

const commit = (label: string, value: string): void => {
  const el = input(label);
  fireEvent.focus(el);
  fireEvent.change(el, { target: { value } });
  fireEvent.blur(el);
};

const pickKind = (name: string): void => {
  fireEvent.click(screen.getByRole("button", { name }));
};

describe("Scale.Editor", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const renderAs = async (key: scale.Key, as: FC<PropsWithChildren>): Promise<void> => {
    await act(async () => {
      render(
        <Suspense>
          <Scale.Editor scale={key} />
        </Suspense>,
        { wrapper: as },
      );
    });
    await screen.findByText("Scale by");
  };

  const renderEditor = async (key: scale.Key): Promise<void> => {
    await renderAs(key, wrapper);
    // The fields stay read-only until the Core answers what the user can edit.
    await screen.findByLabelText("Unit of the reading");
  };

  it("should save the units", async () => {
    const key = await createScale();
    await renderEditor(key);
    commit("Unit of the value", "bar");
    await waitFor(async () => expect((await stored(key)).outputUnit).toBe("bar"));
  });

  it("should save the serial number", async () => {
    const key = await createScale();
    await renderEditor(key);
    commit("Serial number", "88213");
    await waitFor(async () => expect((await stored(key)).serialNumber).toBe("88213"));
  });

  it("should save a new value at a point", async () => {
    const key = await createScale();
    await renderEditor(key);
    commit("Value at point 2", "450");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "map",
        preScaled: { lower: 0.5, upper: 4.5 },
        scaled: { lower: 0, upper: 450 },
      }),
    );
  });

  it("should store the points in order of reading and keep the lines in place", async () => {
    const key = await createScale();
    await renderEditor(key);
    commit("Reading at point 1", "9");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "map",
        preScaled: { lower: 4.5, upper: 9 },
        scaled: { lower: 500, upper: 0 },
      }),
    );
    expect(input("Reading at point 1").value).toBe("9");
    expect(input("Reading at point 2").value).toBe("4.5");
  });

  it("should refuse two points with one reading and keep the stored curve", async () => {
    const key = await createScale();
    await renderEditor(key);
    const { curve } = await stored(key);
    commit("Reading at point 1", "4.5");
    expect(
      await screen.findByText("The two points must have different readings"),
    ).toBeTruthy();
    expect((await stored(key)).curve).toEqual(curve);
  });

  it("should keep the same line when the kind changes", async () => {
    const key = await createScale();
    await renderEditor(key);
    pickKind("Linear");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "linear",
        slope: 125,
        offset: -62.5,
      }),
    );
    pickKind("Polynomial");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "polynomial",
        coeffs: [-62.5, 125],
      }),
    );
  });

  it("should keep the points when a map becomes a table", async () => {
    const key = await createScale();
    await renderEditor(key);
    pickKind("Table");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "table",
        breakpoints: [
          { preScaled: 0.5, scaled: 0 },
          { preScaled: 4.5, scaled: 500 },
        ],
      }),
    );
  });

  it("should turn a table into the line from its first to its last point", async () => {
    const key = await createScale({
      curve: {
        type: "table",
        breakpoints: [
          { preScaled: 0, scaled: 0 },
          { preScaled: 1, scaled: 20 },
          { preScaled: 2, scaled: 50 },
        ],
      },
    });
    await renderEditor(key);
    pickKind("Two points");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "map",
        preScaled: { lower: 0, upper: 2 },
        scaled: { lower: 0, upper: 50 },
      }),
    );
  });

  it("should bring back every point of a table after a look at other kinds", async () => {
    const curve: scale.New["curve"] = {
      type: "table",
      breakpoints: [
        { preScaled: 0, scaled: 0 },
        { preScaled: 1, scaled: 20 },
        { preScaled: 2, scaled: 50 },
      ],
    };
    const key = await createScale({ curve });
    await renderEditor(key);
    pickKind("Linear");
    pickKind("Polynomial");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "polynomial",
        coeffs: [0, 25],
      }),
    );
    pickKind("Table");
    await waitFor(async () => expect((await stored(key)).curve).toEqual(curve));
  });

  it("should change the kind of an edited curve, not of the one before it", async () => {
    const key = await createScale();
    await renderEditor(key);
    pickKind("Linear");
    commit("Offset", "0");
    pickKind("Two points");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "map",
        preScaled: { lower: 0, upper: 10 },
        scaled: { lower: 0, upper: 1250 },
      }),
    );
  });

  it("should name the unit of a slope only with both units", async () => {
    const key = await createScale({
      inputUnit: "",
      curve: { type: "linear", slope: 125, offset: 0 },
    });
    await renderEditor(key);
    expect(screen.queryByText(/per/)).toBeNull();
    commit("Unit of the reading", "V");
    expect(await screen.findByText("psi per V")).toBeTruthy();
  });

  it("should show a table out of order as an error and keep the stored one", async () => {
    const curve: scale.New["curve"] = {
      type: "table",
      breakpoints: [
        { preScaled: 0, scaled: 0 },
        { preScaled: 1, scaled: 20 },
      ],
    };
    const key = await createScale({ curve });
    await renderEditor(key);
    commit("Reading (V) 1", "5");
    expect(
      await screen.findByText("Each reading must be higher than the one before it"),
    ).toBeTruthy();
    expect((await stored(key)).curve).toEqual(curve);
  });

  it("should replace an empty table with a curve of another kind", async () => {
    const key = await createScale({
      curve: {
        type: "table",
        breakpoints: [
          { preScaled: 0, scaled: 0 },
          { preScaled: 1, scaled: 20 },
        ],
      },
    });
    await renderEditor(key);
    for (let i = 0; i < 2; i++)
      fireEvent.click(screen.getByRole("button", { name: "Remove point 1" }));
    expect(await screen.findByText("A table needs at least two points")).toBeTruthy();
    pickKind("Linear");
    await waitFor(async () =>
      expect((await stored(key)).curve).toEqual({
        type: "linear",
        slope: 1,
        offset: 0,
      }),
    );
  });

  it("should show the fields without letting a viewer change them", async () => {
    const key = await createScale({ serialNumber: "88213" });
    const viewer = await createAsyncSynnaxWrapper({
      client: await new RoleClients(client).get("Viewer"),
    });
    await renderAs(key, viewer);
    expect(screen.getByText("88213")).toBeTruthy();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("button", { name: "Linear" })).toBeNull();
  });
});
