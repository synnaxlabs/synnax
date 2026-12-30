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
import { Telem } from "@synnaxlabs/lyra/telem";
import { clickInPage } from "@synnaxlabs/lyra/testutil";
import { Theming } from "@synnaxlabs/lyra/theming";
import { id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render,
  type RenderResult,
  waitFor,
} from "@testing-library/react";
import {
  createElement,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  useState,
} from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";

import { Project } from "@/project";
import { Scale } from "@/scale";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const createScale = async (extra: Partial<scale.New> = {}): Promise<scale.Scale> =>
  await client.scales.create({
    name: `PT ${id.create()}`,
    rawUnit: "V",
    scaledUnit: "psi",
    curve: { type: "linear", slope: 125, offset: 0 },
    ...extra,
  });

describe("Scale.Picker", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  interface Rendered extends RenderResult {
    /** @returns the scale that the picker names. */
    value: () => scale.Key | undefined;
  }

  const renderPicker = (
    props: Partial<Scale.PickerProps> = {},
    as: FC<PropsWithChildren> = wrapper,
  ): Rendered => {
    let current = props.value;
    const Harness = (): ReactElement => {
      const [value, setValue] = useState(props.value);
      return (
        <Theming.Provider theme={Theming.SYNNAX_LIGHT}>
          <Scale.Picker
            onCreate={vi.fn()}
            {...props}
            value={value}
            onChange={(next) => {
              current = next;
              setValue(next);
            }}
          />
        </Theming.Provider>
      );
    };
    return Object.assign(render(<Harness />, { wrapper: as }), {
      value: () => current,
    });
  };

  const openPicker = async (c: Rendered, term = ""): Promise<void> => {
    fireEvent.click(await c.findByRole("button", { name: /^Library scale/ }));
    const search = await c.findByPlaceholderText("Search scales...");
    if (term !== "") fireEvent.change(search, { target: { value: term } });
  };

  // A listed option can render again between a find and a later click, so the click
  // finds the option as it acts.
  const pick = async (name: string): Promise<void> =>
    await clickInPage(page.getByRole("option", { name, exact: true }));

  it("should pick a scale by its serial number", async () => {
    const serialNumber = id.create();
    const s = await createScale({ serialNumber });
    const c = renderPicker();
    await openPicker(c, serialNumber);
    await pick(s.name);
    await waitFor(() => expect(c.value()).toBe(s.key));
  });

  it("should leave out the scales of other projects in a document", async () => {
    const [own, other] = await client.projects.create([
      { name: id.create() },
      { name: id.create() },
    ]);
    const term = id.create();
    const createIn = async (project?: string): Promise<string> =>
      (await createScale({ name: `${term} ${id.create()}`, project })).name;
    const names = [await createIn(), await createIn(own.key)];
    const foreign = await createIn(other.key);
    const Document = ({ children }: PropsWithChildren): ReactElement =>
      createElement(
        wrapper,
        null,
        <Project.DocumentProvider value={own.key}>{children}</Project.DocumentProvider>,
      );
    const c = renderPicker({}, Document);
    await openPicker(c, term);
    for (const name of names)
      await waitFor(() => expect(c.getByRole("option", { name })).toBeTruthy());
    expect(c.queryByRole("option", { name: foreign })).toBeNull();
  });

  it("should turn scaling off from No scale", async () => {
    const s = await createScale();
    const c = renderPicker({ value: s.key });
    await openPicker(c);
    await pick("No scale");
    await waitFor(() => expect(c.value()).toBeUndefined());
  });

  it("should create a scale with no name from Create scale, and close", async () => {
    const onCreate = vi.fn();
    const c = renderPicker({ onCreate });
    await openPicker(c);
    await pick("Create scale");
    await waitFor(() => expect(onCreate).toHaveBeenCalledExactlyOnceWith(""));
    await waitFor(() =>
      expect(c.queryByPlaceholderText("Search scales...")).toBeNull(),
    );
    expect(c.value()).toBeUndefined();
  });

  it("should create a scale named after the search text", async () => {
    const onCreate = vi.fn();
    const term = `LC ${id.create()}`;
    const c = renderPicker({ onCreate });
    await openPicker(c, term);
    await pick(`Create scale "${term}"`);
    await waitFor(() => expect(onCreate).toHaveBeenCalledExactlyOnceWith(term));
  });

  it("should not offer a new scale to a user who cannot create one", async () => {
    const viewer = await createAsyncSynnaxWrapper({
      client: await new RoleClients(client).get("Viewer"),
    });
    // A render as a user who is not an admin suspends at first.
    let c: Rendered | undefined;
    await act(async () => {
      c = renderPicker({}, viewer);
    });
    if (c == null) throw new Error("expected a render");
    await openPicker(c);
    expect(await c.findByRole("option", { name: "No scale" })).toBeTruthy();
    await act(async () => {});
    expect(c.queryByRole("option", { name: "Create scale" })).toBeNull();
  });

  it("should dim a scale that takes another unit, and still let the user pick it", async () => {
    const tag = id.create();
    const fits = await createScale({ name: `Fits ${tag}` });
    const other = await createScale({ name: `Other ${tag}`, rawUnit: "mA" });
    const c = renderPicker({ rawUnit: "V" });
    await openPicker(c, tag);
    const color = async ({ name }: scale.Scale): Promise<string> =>
      getComputedStyle(await c.findByText(name)).color;
    expect(await color(other)).not.toBe(await color(fits));
    await pick(other.name);
    await waitFor(() => expect(c.value()).toBe(other.key));
  });

  it("should mark a scale whose calibration is overdue", async () => {
    const due = Telem.Text.toUTCDay(TimeStamp.now().sub(TimeSpan.days(30)));
    const s = await createScale({ due });
    const c = renderPicker();
    await openPicker(c, s.name);
    const option = await c.findByRole("option", { name: s.name });
    expect(option.textContent).toContain("Overdue");
  });
});
