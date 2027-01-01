// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, render, screen, waitFor, within } from "@testing-library/react";
import { type ComponentProps, type ReactElement, useState } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/platform/channel";
import { createConsoleWrapper } from "@/testutil";

const FOLDERS = ["engine", "engine.fuel", "engine.ox", "valves"];

interface HarnessProps extends Partial<ComponentProps<typeof Channel.PathInput>> {
  initial: string;
}

const Harness = ({ initial, ...rest }: HarnessProps): ReactElement => {
  const [value, setValue] = useState(initial);
  return (
    <>
      <button type="button">Outside</button>
      <Channel.PathInput
        aria-label="Path"
        folders={FOLDERS}
        {...rest}
        value={value}
        onChange={setValue}
      />
    </>
  );
};

const renderInput = async (props: HarnessProps): Promise<HTMLInputElement> => {
  const { wrapper } = await createConsoleWrapper({ client: null });
  render(<Harness {...props} />, { wrapper });
  return await screen.findByLabelText<HTMLInputElement>("Path");
};

const click = async (el: Element): Promise<void> =>
  await act(async () => await userEvent.click(el));

const type = async (input: Element, text: string): Promise<void> =>
  await act(async () => await userEvent.type(input, text));

const press = async (keys: string): Promise<void> =>
  await act(async () => await userEvent.keyboard(keys));

/** Finds the open list, once it has its place below the field. */
const findFolders = async (): Promise<HTMLElement> => {
  const list = await screen.findByRole("dialog", { name: "Folders" });
  await waitFor(() => expect(list.style.width).not.toBe(""));
  return list;
};

const awaitClosed = async (): Promise<void> =>
  await waitFor(() =>
    expect(screen.queryByRole("dialog", { name: "Folders" })).toBeNull(),
  );

const textOf = (option: HTMLElement): string =>
  [...option.childNodes]
    .map((node) => node.textContent)
    .join(" ")
    .trim();

const optionsOf = (list: HTMLElement): string[] =>
  within(list).getAllByRole("option").map(textOf);

const openAll = async (): Promise<HTMLElement> => {
  await click(screen.getByRole("button", { name: "Choose folder" }));
  return await findFolders();
};

const pick = async (list: HTMLElement, name: string): Promise<void> =>
  await click(within(list).getByRole("option", { name }));

describe("PathInput", () => {
  it("should open no list when the user only clicks the field", async () => {
    const input = await renderInput({ initial: "engine.ox.tank" });
    await click(input);
    expect(document.activeElement).toBe(input);
    expect(screen.queryByRole("dialog", { name: "Folders" })).toBeNull();
  });

  it("should put a name in the folder that the user picks and keep the focus", async () => {
    const input = await renderInput({ initial: "engine.ox.tank" });
    const list = await openAll();
    expect(optionsOf(list)).toEqual([
      "engine",
      "fuel engine",
      "ox engine",
      "valves",
      "No folder",
    ]);
    await pick(list, "fuel engine");
    expect(input.value).toBe("engine.fuel.tank");
    expect(document.activeElement).toBe(input);
    await awaitClosed();
  });

  it("should mark the folder of the name in the list", async () => {
    await renderInput({ initial: "engine.ox.tank" });
    const list = await openAll();
    expect(textOf(within(list).getByRole("option", { selected: true }))).toBe(
      "ox engine",
    );
  });

  it("should take a name out of its folder", async () => {
    const input = await renderInput({ initial: "engine.ox.tank" });
    await pick(await openAll(), "No folder");
    expect(input.value).toBe("tank");
  });

  it("should offer no way out of a folder to a name that has none", async () => {
    await renderInput({ initial: "tank" });
    expect(optionsOf(await openAll())).not.toContain("No folder");
  });

  it("should complete a folder with Enter and take the name after it", async () => {
    const input = await renderInput({ initial: "" });
    await type(input, "eng");
    await findFolders();
    await press("{Enter}");
    expect(input.value).toBe("engine.");
    await awaitClosed();
    await press("tank");
    expect(input.value).toBe("engine.tank");
  });

  it("should complete a folder that the user types in another case", async () => {
    const input = await renderInput({ initial: "" });
    await type(input, "ENG");
    await findFolders();
    await press("{Enter}");
    expect(input.value).toBe("engine.");
  });

  it("should complete a folder with Tab and leave the field with the next one", async () => {
    const input = await renderInput({ initial: "" });
    await type(input, "engine.f");
    await findFolders();
    await press("{Tab}");
    expect(input.value).toBe("engine.fuel.");
    expect(document.activeElement).toBe(input);
    await awaitClosed();
    await press("{Tab}");
    expect(document.activeElement).not.toBe(input);
  });

  it("should find a folder by its own name", async () => {
    const input = await renderInput({ initial: "" });
    await type(input, "ox");
    const list = await findFolders();
    expect(optionsOf(list)).toEqual(["ox engine"]);
    await pick(list, "ox engine");
    expect(input.value).toBe("engine.ox.");
  });

  it("should keep the typed name when Enter follows a name that starts no folder", async () => {
    const input = await renderInput({ initial: "" });
    await type(input, "ox");
    await findFolders();
    await press("{Enter}");
    expect(input.value).toBe("ox");
  });

  it("should close the list with Escape and open it with the down arrow", async () => {
    const input = await renderInput({ initial: "" });
    await type(input, "eng");
    await findFolders();
    await press("{Escape}");
    await awaitClosed();
    expect(input.value).toBe("eng");
    expect(document.activeElement).toBe(input);
    await press("{ArrowDown}");
    expect(optionsOf(await findFolders())).toHaveLength(FOLDERS.length);
  });

  it("should close the list when the user leaves the field", async () => {
    const input = await renderInput({ initial: "" });
    await type(input, "eng");
    await findFolders();
    await click(screen.getByRole("button", { name: "Outside" }));
    await awaitClosed();
    expect(input.value).toBe("eng");
  });

  it("should say when no folder exists", async () => {
    await renderInput({ initial: "", folders: [] });
    await click(screen.getByRole("button", { name: "Choose folder" }));
    expect(await screen.findByText("No folders yet")).toBeTruthy();
  });

  it("should show the planned name after a folder with no name", async () => {
    const input = await renderInput({
      initial: "engine.ox.",
      planned: "engine.ox.daq_AIN0",
    });
    expect(screen.getByText("daq_AIN0")).toBeTruthy();
    await type(input, "tank");
    expect(screen.queryByText("daq_AIN0")).toBeNull();
  });

  it("should show the planned name after a folder that the Core makes a handle of", async () => {
    await renderInput({ initial: "Fuel tank.", planned: "fuel_tank.daq_ain0" });
    expect(screen.getByText("daq_ain0")).toBeTruthy();
  });

  it("should show no planned name of another folder", async () => {
    await renderInput({ initial: "engine.fuel.", planned: "engine.ox.daq_AIN0" });
    expect(screen.getByText("engine.fuel.")).toBeTruthy();
    expect(screen.queryByText(/daq_AIN0/)).toBeNull();
  });

  it("should dim the folder until the user edits the path", async () => {
    const input = await renderInput({ initial: "engine.ox.tank" });
    const folder = screen.getByText("engine.ox.");
    const name = folder.parentElement;
    if (name == null) throw new Error("the folder has no name after it");
    expect(getComputedStyle(folder).color).not.toBe(getComputedStyle(name).color);
    const transparent = "rgba(0, 0, 0, 0)";
    expect(getComputedStyle(input).color).toBe(transparent);
    await click(input);
    expect(getComputedStyle(input).color).not.toBe(transparent);
    expect(getComputedStyle(name).visibility).toBe("hidden");
  });

  it("should offer no folders while it is disabled", async () => {
    const input = await renderInput({ initial: "engine.ox.tank", disabled: true });
    expect(input.disabled).toBe(true);
    expect(screen.queryByRole("button", { name: "Choose folder" })).toBeNull();
  });
});
