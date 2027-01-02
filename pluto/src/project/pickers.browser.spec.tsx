// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, type project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { type ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Channel } from "@/channel";
import { Enumeration } from "@/enumeration";
import { Project } from "@/project";
import { Scale } from "@/scale";
import { Schematic } from "@/schematic";
import { createSynnaxWrapper } from "@/testutil";

const client = createTestClient();
const wrapper = createSynnaxWrapper({ client });

interface Created {
  key: string | number;
  name: string;
}

interface Case {
  picker: string;
  create: (name: string, project?: project.Key) => Promise<Created>;
  /** Renders the picker with the record picked, or with nothing picked. */
  renderPicker: (picked?: Created) => ReactElement;
}

const CASES: Case[] = [
  {
    picker: "channel",
    create: async (name, project) =>
      await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
        project,
      }),
    renderPicker: (picked) => (
      <Channel.SelectSingle value={Number(picked?.key ?? 0)} onChange={vi.fn()} />
    ),
  },
  {
    picker: "scale",
    create: async (name, project) =>
      await client.scales.create({
        name,
        rawUnit: "V",
        scaledUnit: "psi",
        curve: { type: "linear", slope: 125, offset: 0 },
        project,
      }),
    renderPicker: (picked) => (
      <Scale.Picker
        value={picked?.key as string}
        onChange={vi.fn()}
        onCreate={vi.fn()}
      />
    ),
  },
  {
    picker: "enumeration",
    create: async (name, project) =>
      await client.enumerations.create({ name, entries: [], project }),
    renderPicker: (picked) => (
      <Enumeration.SelectSingle value={picked?.key as string} onChange={vi.fn()} />
    ),
  },
  {
    picker: "symbol",
    create: async (name, project) =>
      await client.schematics.symbols.create({
        name,
        data: { drawing: { type: "svg", markup: "<svg></svg>" }, handles: [] },
        project,
      }),
    renderPicker: (picked) => (
      <Schematic.Symbol.SelectSingle value={picked?.key as string} onChange={vi.fn()} />
    ),
  },
];

describe.each(CASES)("The $picker picker", ({ picker, create, renderPicker }) => {
  /** Creates one record in each place, and renders the picker in the document. */
  const open = async (isGlobal: boolean) => {
    const [own, other] = await client.projects.create([
      { name: id.create() },
      { name: id.create() },
    ]);
    const prefix = `p${id.create()}`;
    await create(`${prefix}_own`, own.key);
    await create(`${prefix}_other`, other.key);
    await create(`${prefix}_global`);
    await render(
      <Project.DocumentProvider value={isGlobal ? undefined : own.key}>
        {renderPicker()}
      </Project.DocumentProvider>,
      { wrapper },
    );
    await page
      .getByRole("button", { name: new RegExp(`select ${picker}`, "i") })
      .click();
    await page.getByPlaceholder(/^search/i).fill(prefix);
    return prefix;
  };

  /** @returns the records with the prefix that the list offers, with their marks. */
  const offered = (prefix: string) =>
    page
      .getByRole("option")
      .elements()
      .filter(({ textContent }) => textContent.startsWith(prefix))
      .map((option) => ({
        scope: /_(own|other|global)/.exec(option.textContent)?.[1],
        isMarked: option.textContent.endsWith("Global"),
      }))
      .toSorted((a, b) => (a.scope ?? "").localeCompare(b.scope ?? ""));

  it("should offer the records of the project and the global ones, which it marks", async () => {
    const prefix = await open(false);
    await expect
      .poll(() => offered(prefix))
      .toEqual([
        { scope: "global", isMarked: true },
        { scope: "own", isMarked: false },
      ]);
  });

  it("should offer only global records to a global document, with no mark", async () => {
    const prefix = await open(true);
    await expect
      .poll(() => offered(prefix))
      .toEqual([{ scope: "global", isMarked: false }]);
  });

  it("should name a picked record that the document can no longer refer to", async () => {
    const [own, other] = await client.projects.create([
      { name: id.create() },
      { name: id.create() },
    ]);
    const picked = await create(`p${id.create()}`, other.key);
    await render(
      <Project.DocumentProvider value={own.key}>
        {renderPicker(picked)}
      </Project.DocumentProvider>,
      { wrapper },
    );
    await expect.element(page.getByText(picked.name)).toBeVisible();
  });
});
