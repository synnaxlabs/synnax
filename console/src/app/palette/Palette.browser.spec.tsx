// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, assert, describe, expect, it, vi } from "vitest";

import { Command } from "@/app/command";
import { Palette } from "@/app/palette";
import { Command as FeatureCommand } from "@/feature/command";
import { Modals } from "@/platform/modals";
import {
  createConsoleWrapper,
  MONACO_TIMEOUT,
  selectTestProject,
  uniqueToken,
} from "@/testutil";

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

/** Whether the element shows at its center, so no box clips or covers it there. */
const showsAtCenter = (el: Element): boolean => {
  const { left, top, width, height } = el.getBoundingClientRect();
  const hit = document.elementFromPoint(left + width / 2, top + height / 2);
  return hit != null && el.contains(hit);
};

const findResult = async (name: string): Promise<HTMLElement> =>
  await waitFor(() => {
    const result = screen
      .getAllByRole("option")
      .find(({ textContent }) => textContent?.includes(name));
    if (result == null) throw new Error(`no result for ${name}`);
    return result;
  });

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

  it("should open empty from its button after a query", async () => {
    await renderAppPalette();
    fireEvent.change(await openPalette(), { target: { value: READ_DOCS } });
    const input = await paletteInput();
    await act(async () => {
      fireEvent.keyDown(input, { key: "Escape", code: "Escape" });
    });
    expect(document.querySelector(".console-palette__input")).toBeNull();
    expect((await openPalette()).value).toBe("");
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

  describe("description", () => {
    const createChannels = async (
      client: ReturnType<typeof createTestClient>,
      tok: string,
      description: string,
    ) => {
      const index = await client.channels.create({
        name: uniqueName("time"),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      const [byName, byDescription] = await client.channels.create([
        {
          name: `${tok}_pt`,
          dataType: DataType.FLOAT32,
          index: index.key,
          description: `Pressure at the ${tok} outlet`,
        },
        {
          name: uniqueName("pt"),
          dataType: DataType.FLOAT32,
          index: index.key,
          description,
        },
      ]);
      return { byName, byDescription };
    };

    it("should show the matched part after the name, and keep the facts at the end", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const { byName, byDescription } = await createChannels(
        client,
        tok,
        `Pressure at the inlet, upstream of the ${tok} filter`,
      );
      fireEvent.change(await openPalette(), { target: { value: tok } });
      const described = await findResult(byDescription.name);
      const named = await findResult(byName.name);
      const snippet = `\u2026of the ${tok} filter`;
      await waitFor(() => expect(described.textContent).toContain(snippet));
      const text = described.textContent ?? "";
      expect(text.indexOf(byDescription.name)).toBeLessThan(text.indexOf(snippet));
      expect(text.indexOf(snippet)).toBeLessThan(text.indexOf("float32"));
      const mark = described.querySelector("mark");
      expect(mark?.textContent).toBe(tok);
      expect(named.textContent).not.toContain("outlet");
      const fact = (result: HTMLElement): HTMLElement =>
        within(result).getByText("float32");
      expect(fact(described).getBoundingClientRect().right).toBe(
        fact(named).getBoundingClientRect().right,
      );
      assert(mark != null);
      expect(getComputedStyle(mark).fontSize).toBe(
        getComputedStyle(fact(named)).fontSize,
      );
    });

    it("should leave the matched part room beside a name too long for the line", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const [ch] = await client.channels.create([
        {
          name: uniqueName(
            "inlet_line_pressure_behind_the_strainer_ahead_of_the_valve",
          ),
          dataType: DataType.FLOAT32,
          virtual: true,
          description: `Read for the ${tok} check`,
        },
      ]);
      fireEvent.change(await openPalette(), { target: { value: tok } });
      const result = await findResult(ch.name);
      const mark = await waitFor(() => {
        const found = result.querySelector("mark");
        if (found == null) throw new Error("no matched word");
        return found;
      });
      expect(showsAtCenter(mark)).toBe(true);
    });

    it("should keep the facts in view under a long description in a short pane", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const lines = Array.from(
        { length: 8 },
        (_, i) => `Line ${i} of the ${tok} notes`,
      );
      const index = await client.channels.create({
        name: uniqueName("time"),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      const ch = await client.channels.create({
        name: uniqueName("pt"),
        dataType: DataType.FLOAT32,
        index: index.key,
        description: lines.join("\n"),
      });
      fireEvent.change(await openPalette(), { target: { value: tok } });
      await findResult(ch.name);
      const fact = await screen.findByText(`Indexed by ${index.name}`);
      expect(showsAtCenter(fact)).toBe(true);
    });

    it("should count back the words of the match when no space comes before it", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const { byDescription } = await createChannels(
        client,
        tok,
        `wiring/harness/J12/pin_4/${tok}`,
      );
      fireEvent.change(await openPalette(), { target: { value: tok } });
      const described = await findResult(byDescription.name);
      await waitFor(() =>
        expect(described.textContent).toContain(`\u2026pin_4/${tok}`),
      );
      expect(described.textContent).not.toContain("harness");
    });

    it("should show a description that matches at its start whole", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const { byDescription } = await createChannels(client, tok, `${tok} outlet`);
      fireEvent.change(await openPalette(), { target: { value: tok } });
      const described = await findResult(byDescription.name);
      await waitFor(() => expect(described.textContent).toContain(`${tok} outlet`));
      expect(described.textContent).not.toContain("\u2026");
    });
  });
});
