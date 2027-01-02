// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type enumeration, schematic, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { clickInPage } from "@synnaxlabs/lyra/testutil";
import { id } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render,
  type RenderResult,
  waitFor,
} from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";

import { Access } from "@/access";
import { Enumeration } from "@/enumeration";
import { Project } from "@/project";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Enumeration select", () => {
  let wrapper: FC<PropsWithChildren>;
  let created: enumeration.Enumeration[];
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    const prefix = id.create();
    created = await client.enumerations.create([
      { name: `${prefix} b`, entries: [] },
      { name: `${prefix} a`, entries: [] },
    ]);
  });

  const query = (): enumeration.RetrieveMultipleParams => ({
    where: { key: { in: created.map((e) => e.key) } },
  });

  it("should list the enumerations by name and pick one", async () => {
    const [b, a] = created;
    const onChange = vi.fn();
    const c = render(
      <Enumeration.SelectSingle
        value={undefined}
        onChange={onChange}
        query={query()}
        virtual={false}
      />,
      { wrapper },
    );
    fireEvent.click(c.getByRole("button", { name: "Enumeration" }));
    await waitFor(() =>
      expect(c.getAllByRole("option").map((o) => o.textContent)).toEqual([
        a.name,
        b.name,
      ]),
    );
    fireEvent.click(c.getByText(a.name));
    expect(onChange).toHaveBeenCalledWith(a.key, expect.anything());
  });

  it("should leave out the enumerations that the filter rejects", async () => {
    const [b, a] = created;
    const c = render(
      <Enumeration.SelectSingle
        value={undefined}
        onChange={vi.fn()}
        query={query()}
        filter={(e) => e.key !== a.key}
        virtual={false}
      />,
      { wrapper },
    );
    fireEvent.click(c.getByRole("button", { name: "Enumeration" }));
    expect(await c.findByText(b.name)).toBeTruthy();
    expect(c.queryByText(a.name)).toBeNull();
  });

  it("should leave out the enumerations of other projects in a document", async () => {
    const [own, other] = await client.projects.create([
      { name: id.create() },
      { name: id.create() },
    ]);
    const [mine, foreign] = await client.enumerations.create([
      { name: `${id.create()} mine`, entries: [], project: own.key },
      { name: `${id.create()} foreign`, entries: [], project: other.key },
    ]);
    created.push(mine, foreign);
    const [b, a] = created;
    const c = render(
      <Project.DocumentProvider value={own.key}>
        <Enumeration.SelectSingle
          value={undefined}
          onChange={vi.fn()}
          query={query()}
          filter={(e) => e.key !== a.key}
          virtual={false}
        />
      </Project.DocumentProvider>,
      { wrapper },
    );
    fireEvent.click(c.getByRole("button", { name: "Enumeration" }));
    await waitFor(() =>
      expect(c.getAllByRole("option").map((o) => o.textContent)).toHaveLength(2),
    );
    expect(c.getByText(b.name)).toBeTruthy();
    expect(c.getByText(mine.name)).toBeTruthy();
  });

  it("should show the named entries of an enumeration in its option", async () => {
    const e = await client.enumerations.create({
      name: id.create(),
      entries: [
        { key: id.create(), name: "Open", value: 0, abnormal: false },
        { key: id.create(), name: "", value: 1, abnormal: false },
        { key: id.create(), name: "Closed", value: 2, abnormal: true },
      ],
    });
    const c = render(
      <Enumeration.SelectSingle
        value={undefined}
        onChange={vi.fn()}
        query={{ where: { key: { in: [e.key] } } }}
        virtual={false}
      />,
      { wrapper },
    );
    fireEvent.click(c.getByRole("button", { name: "Enumeration" }));
    const option = await c.findByRole("option", { name: e.name });
    expect(option.textContent).toBe(`${e.name}Open, Closed`);
  });

  it("should keep an option with many entries at the height of a list item", async () => {
    const names = Array.from({ length: 12 }, (_, i) => `A long entry name ${i}`);
    const e = await client.enumerations.create({
      name: id.create(),
      entries: names.map((name, value) => ({
        key: id.create(),
        name,
        value,
        abnormal: false,
      })),
    });
    const Wrapper = wrapper;
    // The theme sets the type sizes that the height of an option comes from.
    await renderThemed(
      <Wrapper>
        <Enumeration.SelectSingle
          value={undefined}
          onChange={vi.fn()}
          query={{ where: { key: { in: [e.key] } } }}
        />
      </Wrapper>,
    );
    await clickInPage(page.getByRole("button", { name: "Enumeration" }));
    const option = page.getByRole("option", { name: e.name });
    await expect.element(option).toBeVisible();
    // A virtual list puts each option one item height below the last, so a taller
    // option covers the next.
    const itemHeight = parseFloat(
      getComputedStyle(option.element()).getPropertyValue("--pluto-list-item-height"),
    );
    const { height, right } = option.element().getBoundingClientRect();
    expect(height).toBeCloseTo(itemHeight, 0);
    const entries = option.getByText(names.join(", ")).element();
    expect(entries.getBoundingClientRect().right).toBeLessThanOrEqual(right);
  });

  it("should let the dialog grow taller than the cap of other selects", async () => {
    const Wrapper = wrapper;
    // The theme holds the 250 px cap of a select dialog that this one must beat.
    await renderThemed(
      <Wrapper>
        <Enumeration.SelectSingle
          value={undefined}
          onChange={vi.fn()}
          query={query()}
        />
      </Wrapper>,
    );
    await clickInPage(page.getByRole("button", { name: "Enumeration" }));
    const option = page.getByRole("option", { name: created[1].name });
    await expect.element(option).toBeVisible();
    const dialog = option.element().closest<HTMLElement>(".lyra-select__dialog");
    if (dialog == null) throw new Error("expected the option in a select dialog");
    await expect.poll(() => getComputedStyle(dialog).maxHeight).toBe("480px");
  });

  /** Creates count schematics whose select nodes use e. */
  const createSchematicsUsing = async (
    e: enumeration.Enumeration,
    count: number,
  ): Promise<void> => {
    const project = await client.projects.create({ name: id.create() });
    const config = schematic.nodeConfigZ.parse({
      variant: "select",
      enumeration: e.key,
    });
    for (let i = 0; i < count; i++)
      await client.schematics.create({
        project: project.key,
        name: id.create(),
        nodes: [{ key: "select", position: { x: 0, y: 0 }, zIndex: 0, config }],
      });
  };

  /** Creates a table whose readout cell uses e. */
  const createTableUsing = async (e: enumeration.Enumeration): Promise<void> => {
    const project = await client.projects.create({ name: id.create() });
    const config = table.cellConfigZ.parse({ variant: "readout", enumeration: e.key });
    await client.tables.create({
      project: project.key,
      name: id.create(),
      rows: [{ key: "row", size: 36, cells: [{ key: "cell", config }] }],
      columns: [{ key: "column", size: 100 }],
    });
  };

  /** Creates an ICD whose JSON field links e. */
  const createICDUsing = async (e: enumeration.Enumeration): Promise<void> => {
    await client.icds.create({
      name: id.create(),
      messages: [
        {
          name: "Status",
          payload: {
            format: "json",
            fields: [
              {
                type: "integer",
                name: "valve",
                pointer: "/valve",
                states: { enumeration: e.key, words: [] },
              },
            ],
          },
        },
      ],
    });
  };

  /** Opens the edit view of e from the option menu of a select that lists it. */
  const openEdit = async (e: enumeration.Enumeration): Promise<RenderResult> => {
    const Harness = (): ReactElement => {
      Access.useEnsurePermissions({});
      return (
        <Enumeration.SelectSingle
          value={undefined}
          onChange={vi.fn()}
          query={{ where: { key: { in: [e.key] } } }}
          virtual={false}
        />
      );
    };
    let c!: RenderResult;
    // The harness suspends until the permissions load.
    await act(async () => {
      c = render(<Harness />, { wrapper });
    });
    fireEvent.click(
      await c.findByRole("button", { name: "Enumeration" }, { timeout: 5000 }),
    );
    const option = (await c.findByText(e.name)).closest("[role=option]");
    if (option == null) throw new Error("expected an option");
    fireEvent.contextMenu(option);
    fireEvent.click(await c.findByRole("menuitem", { name: "Edit" }));
    return c;
  };

  it("should name the schematics that an edit changes", async () => {
    const e = await client.enumerations.create({ name: id.create(), entries: [] });
    await createSchematicsUsing(e, 2);
    const c = await openEdit(e);
    expect(
      await c.findByText("Changes every use of this enumeration, in 2 schematics."),
    ).toBeTruthy();
  });

  it("should name the schematics, tables, and ICDs that an edit changes", async () => {
    const e = await client.enumerations.create({ name: id.create(), entries: [] });
    await createSchematicsUsing(e, 2);
    await createTableUsing(e);
    await createICDUsing(e);
    const c = await openEdit(e);
    expect(
      await c.findByText(
        "Changes every use of this enumeration, in 2 schematics, 1 table, and 1 ICD.",
      ),
    ).toBeTruthy();
  });

  it("should not count a single use", async () => {
    const e = await client.enumerations.create({ name: id.create(), entries: [] });
    await createICDUsing(e);
    const c = await openEdit(e);
    expect(await c.findByText("Changes every use of this enumeration.")).toBeTruthy();
  });
});
