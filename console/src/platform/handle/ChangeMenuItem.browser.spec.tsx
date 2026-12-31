// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, lineplot, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";

import { renderMenuItem } from "@/platform/device/testutil";
import { Handle } from "@/platform/handle";

const client = createTestClient();

const randomHandle = (): string => `h_${id.create().toLowerCase()}`;

describe("Handle.ChangeMenuItem", () => {
  let project: string;
  beforeAll(async () => {
    project = (await client.projects.create({ name: `Fridge ${id.create()}` })).key;
  });

  const createPlot = async (handle: string): Promise<lineplot.Key> =>
    (await client.linePlots.create({ project, name: `Temps ${handle}`, handle })).key;

  const openFor = async (target: resource.ID): Promise<HTMLInputElement> => {
    await renderMenuItem(<Handle.ChangeMenuItem id={target} />, { client });
    fireEvent.click(await screen.findByText("Change handle"));
    return await screen.findByRole("textbox");
  };

  const open = async (key: lineplot.Key): Promise<HTMLInputElement> =>
    await openFor(lineplot.resourceID(key));

  const save = (input: HTMLInputElement, value: string): void => {
    fireEvent.change(input, { target: { value } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
  };

  it("should save a new handle and close", async () => {
    const handle = randomHandle();
    const key = await createPlot(handle);
    const input = await open(key);
    expect(input.value).toEqual(handle);
    expect(screen.getByText(/^Files and scripts name it by this handle/)).toBeTruthy();
    const next = randomHandle();
    save(input, next);
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect((await client.linePlots.retrieve(key)).handle).toEqual(next);
  });

  it.each([
    [
      "an Arc",
      async () =>
        arc.resourceID(
          (await client.arcs.create({ name: randomHandle(), type: "module" })).key,
        ),
    ],
    [
      "an Arc folder",
      async () => {
        const { key: parent } = await client.arcs.directories.retrieveRoot();
        const created = await client.arcs.directories.create({
          name: randomHandle(),
          parent,
        });
        return arc.directory.resourceID(created.key);
      },
    ],
  ])("should say that imports name %s by its handle", async (_, create) => {
    await openFor(await create());
    expect(
      screen.getByText(/^Files and Arc imports name it by this handle/),
    ).toBeTruthy();
  });

  it("should show why the Core refuses a handle and save a free one", async () => {
    const taken = randomHandle();
    await createPlot(taken);
    const key = await createPlot(randomHandle());
    const input = await open(key);
    save(input, taken);
    await screen.findByText(new RegExp(`with the handle ${taken} already exists`));
    expect(input.value).toEqual(taken);
    const next = randomHandle();
    save(input, next);
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect((await client.linePlots.retrieve(key)).handle).toEqual(next);
  });
});
