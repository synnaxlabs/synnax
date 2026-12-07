// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Command } from "@/app/command";
import { Palette } from "@/app/palette";
import { Command as FeatureCommand } from "@/feature/command";
import { Modals } from "@/platform/modals";
import { createConsoleWrapper, MONACO_TIMEOUT, selectTestProject } from "@/testutil";

const READ_DOCS = "Read documentation";

const renderAppPalette = async () => {
  const client = createTestClient();
  const { wrapper, store } = await createConsoleWrapper({
    client,
    bindings: Command.BINDINGS,
  });
  await selectTestProject(store, client);
  render(
    <>
      <Palette.Palette />
      <Modals.Stack />
    </>,
    { wrapper },
  );
  return { store, client };
};

/**
 * Waits for the palette input. The prefix swaps the search list for the command list,
 * which mounts a fresh input, so every keystroke needs the current one.
 */
const paletteInput = async (): Promise<HTMLInputElement> =>
  await waitFor(() => {
    const input = document.querySelector<HTMLInputElement>(
      ".console-palette__input input",
    );
    if (input == null) throw new Error("palette input not found");
    return input;
  });

const openPalette = async (): Promise<HTMLInputElement> => {
  const btn = document.querySelector<HTMLElement>(".console-palette__btn");
  if (btn == null) throw new Error("palette open button not found");
  fireEvent.click(btn);
  return await paletteInput();
};

/** Presses Ctrl and the key, with Shift when asked. */
const pressChord = async (key: string, shiftKey = false): Promise<HTMLInputElement> => {
  const init = { key, code: `Key${key.toUpperCase()}`, ctrlKey: true, shiftKey };
  await act(async () => {
    fireEvent.keyDown(document.body, init);
  });
  await act(async () => {
    fireEvent.keyUp(document.body, init);
  });
  return await paletteInput();
};

describe("Palette", () => {
  const DOCS_URL = "https://docs.synnaxlabs.com/reference/";

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("should open in command mode from its keyboard trigger", async () => {
    await renderAppPalette();
    const input = await pressChord("P", true);
    expect(input.value).toBe(FeatureCommand.PREFIX);
  });

  it("should open in search mode from its keyboard trigger", async () => {
    await renderAppPalette();
    const input = await pressChord("p");
    expect(input.value).toBe("");
  });

  it(
    "should show the code of a highlighted Arc in its details pane",
    { timeout: MONACO_TIMEOUT },
    async () => {
      const { client } = await renderAppPalette();
      const name = uniqueName("palette_arc");
      await client.arcs.create({
        name,
        type: "module",
        source: { mode: "text", text: { raw: "export func f() i64 { return 1 }" } },
      });
      fireEvent.change(await openPalette(), { target: { value: name } });
      // Monaco renders the code into spans once it loads.
      await waitFor(
        () =>
          expect(
            document.querySelector(".console-code-preview pre span"),
          ).not.toBeNull(),
        { timeout: MONACO_TIMEOUT },
      );
    },
  );

  it("should offer both palette shortcuts when the button is hovered", async () => {
    await renderAppPalette();
    const btn = document.querySelector<HTMLElement>(".console-palette__btn");
    if (btn == null) throw new Error("palette open button not found");
    // The tooltip has to wrap the button itself. The dialog frame accepts no ref and
    // routes onPointerEnter into its own context, so hovering never opens the tip.
    fireEvent.pointerEnter(btn);
    const tip = await waitFor(() => {
      const el = document.querySelector<HTMLElement>(".lyra-tooltip");
      if (el == null) throw new Error("tooltip did not open");
      return el;
    });
    expect(tip.textContent).toContain("Search");
    expect(tip.textContent).toContain("Command palette");
    expect(tip.textContent).toContain("Ctrl");
    expect(tip.textContent).toContain("Shift");
  });

  it("should close on one Escape from the search field", async () => {
    await renderAppPalette();
    const input = await openPalette();
    await act(async () => {
      fireEvent.keyDown(input, { key: "Escape", code: "Escape" });
    });
    expect(document.querySelector(".console-palette__input")).toBeNull();
  });

  it("should run a command selected through the command palette", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    await renderAppPalette();
    fireEvent.change(await openPalette(), { target: { value: FeatureCommand.PREFIX } });
    // The query has to narrow the list to the command. Commands appear as their
    // permission queries answer, and the list is virtual, so a row read off the
    // unfiltered list is recycled out of view before the click reaches it.
    fireEvent.change(await paletteInput(), {
      target: { value: `${FeatureCommand.PREFIX}${READ_DOCS}` },
    });
    const item = await screen.findByRole("option", {
      name: READ_DOCS,
    });
    await act(async () => {
      fireEvent.click(item);
    });
    await waitFor(() => {
      expect(open).toHaveBeenCalledWith(DOCS_URL, "_blank", "noopener,noreferrer");
    });
  });

  it("should run the hovered command once on Enter and close the palette", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    await renderAppPalette();
    fireEvent.change(await openPalette(), { target: { value: FeatureCommand.PREFIX } });
    fireEvent.change(await paletteInput(), {
      target: { value: `${FeatureCommand.PREFIX}${READ_DOCS}` },
    });
    await screen.findByRole("option", { name: READ_DOCS });
    await act(async () => {
      fireEvent.keyDown(window, { key: "Enter", code: "Enter" });
    });
    await act(async () => {
      fireEvent.keyUp(window, { key: "Enter", code: "Enter" });
    });
    await waitFor(() => {
      expect(open).toHaveBeenCalledWith(DOCS_URL, "_blank", "noopener,noreferrer");
    });
    expect(open).toHaveBeenCalledTimes(1);
    await waitFor(() => {
      expect(document.querySelector(".console-palette__input")).toBeNull();
    });
  });
});
