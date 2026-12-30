// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";

import { ContextMenu } from "@/platform/context-menu";
import { renderMenuItem } from "@/platform/device/testutil";

const client = createTestClient();

const randomHandle = (): string => `h_${id.create().toLowerCase()}`;

describe("ContextMenu.ChangeHandleItem", () => {
  let project: string;
  beforeAll(async () => {
    project = (await client.projects.create({ name: "Fridge" })).key;
  });

  const createPlot = async (handle: string): Promise<lineplot.Key> =>
    (await client.linePlots.create({ project, name: "Temps", handle })).key;

  const open = async (key: lineplot.Key): Promise<HTMLInputElement> => {
    await renderMenuItem(
      <ContextMenu.ChangeHandleItem id={lineplot.resourceID(key)} />,
      { client },
    );
    fireEvent.click(await screen.findByText("Change handle"));
    return await screen.findByRole("textbox");
  };

  const save = (input: HTMLInputElement, value: string): void => {
    fireEvent.change(input, { target: { value } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
  };

  it("should save a new handle and close", async () => {
    const handle = randomHandle();
    const key = await createPlot(handle);
    const input = await open(key);
    expect(input.value).toEqual(handle);
    expect(screen.getByText(/^Files and Arc point at it by this handle/)).toBeTruthy();
    const next = randomHandle();
    save(input, next);
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect((await client.linePlots.retrieve(key)).handle).toEqual(next);
  });

  it("should show why the Core refuses a handle and save a free one", async () => {
    const taken = randomHandle();
    await createPlot(taken);
    const key = await createPlot(randomHandle());
    const input = await open(key);
    save(input, taken);
    await screen.findByText(new RegExp(`${taken}.*taken|taken.*${taken}`));
    expect(input.value).toEqual(taken);
    const next = randomHandle();
    save(input, next);
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect((await client.linePlots.retrieve(key)).handle).toEqual(next);
  });
});
