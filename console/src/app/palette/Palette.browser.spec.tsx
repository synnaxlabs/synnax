// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient, newPortChannel } from "@synnaxlabs/client/testutil";
import { canvas, latestSample, readout } from "@synnaxlabs/pluto/ether";
import { scheduler } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, assert, describe, expect, it, onTestFinished, vi } from "vitest";
import { page } from "vitest/browser";

import { Command } from "@/app/command";
import { Palette } from "@/app/palette";
import { Task } from "@/app/task";
import { Tree } from "@/app/tree";
import { Command as FeatureCommand } from "@/feature/command";
import { Modals } from "@/platform/modals";
import { createTestRange } from "@/platform/range/testutil";
import {
  createConsoleWrapper,
  getBySelector,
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
    additionalRegistry: {
      ...canvas.REGISTRY,
      ...latestSample.REGISTRY,
      ...readout.REGISTRY,
    },
    telemetry: true,
  });
  await selectTestProject(store, client);
  render(
    <Task.Context>
      <Tree.Context>
        <Palette.Palette />
        <Modals.Stack />
      </Tree.Context>
    </Task.Context>,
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

/** Resizes the window until the test finishes. */
const setSize = async (width: number, height: number): Promise<void> => {
  const { innerWidth, innerHeight } = window;
  await page.viewport(width, height);
  onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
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
    expect(screen.getByRole("dialog", { name: "Command palette" })).toContainElement(
      input,
    );
    expect(input.value).toBe("");
  });

  it("should search for the text of a command pasted into the search", async () => {
    await renderAppPalette();
    fireEvent.change(await pressChord("p"), { target: { value: ">color theme" } });
    await waitFor(() =>
      expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
        "Change color theme",
      ]),
    );
  });

  it("should search for the text that stays when the prefix goes", async () => {
    const { client } = await renderAppPalette();
    const name = uniqueName("palette_prefix");
    await createTestRange(client, { name });
    fireEvent.change(await pressChord("P", true), { target: { value: `>${name}` } });
    fireEvent.change(await paletteInput(), { target: { value: name } });
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(1));
    expect(screen.getByRole("option").textContent).toContain(name);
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

  it("should name what reads the highlighted channel", async () => {
    const { client } = await renderAppPalette();
    const name = uniqueName("ch");
    await client.channels.create({ name, virtual: true, dataType: DataType.FLOAT32 });
    const reader = uniqueName("reader");
    await client.calculations.create({ name: reader, expression: `return ${name}` });
    fireEvent.change(await openPalette(), { target: { value: name } });
    await findResult(name);
    const label = await screen.findByText("Read by");
    expect(label.nextElementSibling?.textContent).toBe(reader);
  });

  describe("channel plot", () => {
    const getPlot = (): HTMLElement =>
      getBySelector(document.body, ".console-channel-preview");

    it("should draw only the channel where the arrow stops", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const names = Array.from({ length: 5 }, (_, i) => `${tok}_${i}`);
      await client.channels.create(
        names.map((name) => ({ name, dataType: DataType.FLOAT32 })),
      );
      const input = await openPalette();
      fireEvent.change(input, { target: { value: tok } });
      await Promise.all(names.map(findResult));
      await waitFor(() => expect(getPlot().querySelector("canvas")).not.toBeNull());
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const wait = (ms: number): void =>
        act(() => {
          vi.advanceTimersByTime(ms);
        });
      const seen = new Set<Element>();
      for (let i = 0; i < 4; i++) {
        await act(async () => {
          fireEvent.keyDown(input, { key: "ArrowDown", code: "ArrowDown" });
          fireEvent.keyUp(input, { key: "ArrowDown", code: "ArrowDown" });
        });
        seen.add(getPlot());
        wait(100);
        expect(getPlot().querySelector("canvas")).toBeNull();
      }
      expect(seen.size).toBe(4);
      wait(50);
      expect(getPlot().querySelectorAll("canvas")).toHaveLength(2);
      expect(getPlot().querySelector(".pluto-canvas--gl")).toBeNull();
    });

    describe("layout", { timeout: MONACO_TIMEOUT }, () => {
      /** Creates a calculation of an expression and shows its pane, settled. */
      const showCalculation = async (expression: string): Promise<HTMLElement> => {
        const { client } = await renderAppPalette();
        const name = uniqueName("calc");
        await client.calculations.create({ name, expression });
        fireEvent.change(await openPalette(), { target: { value: name } });
        await findResult(name);
        await waitFor(
          () => {
            getBySelector(document.body, ".console-code-preview pre span");
            getBySelector(getPlot(), "canvas");
          },
          { timeout: MONACO_TIMEOUT },
        );
        // The browser reports a cut of the code within two frames.
        await act(async () => {
          await scheduler.nextFrame();
          await scheduler.nextFrame();
        });
        return getBySelector<HTMLElement>(document.body, ".console-palette__pane");
      };

      const linesOf = (n: number): string =>
        [...Array.from({ length: n - 1 }, (_, i) => `v${i} := ${i}`), "return 1"].join(
          "\n",
        );

      const LONG_LINE = `return ${Array.from({ length: 60 }, (_, i) => i).join(" + ")}`;

      it.each([
        ["a short calculation", linesOf(3)],
        ["a calculation of 40 lines", linesOf(40)],
        ["a calculation of one long line", LONG_LINE],
      ])("should keep its place and size over %s", async (_, expression) => {
        await setSize(1400, 900);
        const pane = (await showCalculation(expression)).getBoundingClientRect();
        const head = getBySelector(document.body, ".console-palette__pane-head");
        const code = getBySelector(document.body, ".console-code-preview");
        const path = getBySelector(
          document.body,
          ".console-handle-path",
        ).getBoundingClientRect();
        const plot = getPlot().getBoundingClientRect();
        expect(path.top).toBeGreaterThanOrEqual(head.getBoundingClientRect().bottom);
        expect(plot.top).toBeGreaterThanOrEqual(path.bottom);
        expect(plot.top - path.bottom).toBeLessThanOrEqual(path.height);
        expect(plot.right).toBeCloseTo(pane.right);
        // The border of the pane is at its left edge.
        expect(plot.left - pane.left).toBeLessThanOrEqual(1);
        const body = getBySelector(document.body, ".console-palette__pane-body");
        expect(plot.height / body.getBoundingClientRect().height).toBeCloseTo(0.44, 1);
        const box = code.getBoundingClientRect();
        expect(box.top).toBeGreaterThan(plot.bottom);
        expect(box.bottom).toBeLessThanOrEqual(body.getBoundingClientRect().bottom);
      });

      it("should sit beside the facts in a narrow palette", async () => {
        await setSize(800, 900);
        const pane = (await showCalculation(linesOf(40))).getBoundingClientRect();
        const plot = getPlot().getBoundingClientRect();
        const code = getBySelector(document.body, ".console-code-preview");
        const box = code.getBoundingClientRect();
        expect(plot.left).toBeCloseTo(pane.left);
        expect(plot.width).toBeCloseTo(pane.width / 2, 0);
        expect(box.left).toBeGreaterThan(plot.right);
        expect(box.top).toBeCloseTo(plot.top);
        expect(box.bottom).toBeLessThanOrEqual(plot.bottom);
      });
    });
  });

  it("should keep the list as tall in a narrow palette", async () => {
    await setSize(1400, 900);
    const { client } = await renderAppPalette();
    const name = uniqueName("ch");
    await client.channels.create({ name, dataType: DataType.FLOAT32 });
    const list = (): HTMLElement =>
      getBySelector(document.body, ".console-palette__list");
    fireEvent.change(await openPalette(), { target: { value: name } });
    await findResult(name);
    const { height, width } = list().getBoundingClientRect();
    await setSize(800, 900);
    await waitFor(() => {
      const narrow = list().getBoundingClientRect();
      expect(narrow.width).toBeGreaterThan(width);
      expect(narrow.height).toBeCloseTo(height, 0);
    });
  });

  it("should be as tall for every command as for results, and fit fewer", async () => {
    await setSize(1400, 900);
    const { client } = await renderAppPalette();
    const name = uniqueName("ch");
    await client.channels.create({ name, dataType: DataType.FLOAT32 });
    const heightOf = (): number =>
      getBySelector(document.body, ".console-palette__content").getBoundingClientRect()
        .height;
    fireEvent.change(await openPalette(), { target: { value: name } });
    await findResult(name);
    const results = heightOf();
    fireEvent.change(await paletteInput(), {
      target: { value: FeatureCommand.PREFIX },
    });
    // Commands show as their permission queries answer, in whole items.
    const item = await waitFor(() => screen.getAllByRole("option")[0]);
    await waitFor(() =>
      expect(Math.abs(heightOf() - results)).toBeLessThan(item.offsetHeight / 2),
    );
    fireEvent.change(await paletteInput(), {
      target: { value: `${FeatureCommand.PREFIX}${READ_DOCS}` },
    });
    await waitFor(() => expect(heightOf()).toBeLessThan(results / 2));
  });

  it("should find a channel by its device and its port, and show both after the name", async () => {
    const { client } = await renderAppPalette();
    const name = `DAQ ${uniqueToken()}`;
    const { channel: ch } = await newPortChannel(client, name, "AIN2");
    const input = await openPalette();
    fireEvent.change(input, { target: { value: `${name} ain2` } });
    const result = await findResult(ch.name);
    await waitFor(() => expect(result.textContent).toContain(`${ch.name}${name} AIN2`));
  });

  describe("channel handle and description", () => {
    const createChannels = async (
      client: ReturnType<typeof createTestClient>,
      tok: string,
      handle: string,
    ) => {
      const [byName, byHandle] = await client.channels.create([
        {
          name: `Pressure ${tok} at the outlet`,
          handle: `${tok}_outlet_pt`,
          dataType: DataType.FLOAT32,
        },
        {
          name: uniqueName("pt"),
          handle,
          dataType: DataType.FLOAT32,
        },
      ]);
      return { byName, byHandle };
    };

    it("should show the matched part after the name, and keep the facts at the end", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const { byName, byHandle } = await createChannels(
        client,
        tok,
        `inlet_upstream_of_the_${tok}_filter`,
      );
      fireEvent.change(await openPalette(), { target: { value: tok } });
      const described = await findResult(byHandle.name);
      const named = await findResult(byName.name);
      const snippet = `\u2026of_the_${tok}_filter`;
      await waitFor(() => expect(described.textContent).toContain(snippet));
      const text = described.textContent ?? "";
      expect(text.indexOf(byHandle.name)).toBeLessThan(text.indexOf(snippet));
      expect(text.indexOf(snippet)).toBeLessThan(text.indexOf("float32"));
      const mark = described.querySelector("mark");
      expect(mark?.textContent).toBe(tok);
      expect(named.textContent).not.toContain("_outlet_pt");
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
          handle: `read_for_${tok}`,
          virtual: true,
        },
      ]);
      fireEvent.change(await openPalette(), { target: { value: tok } });
      await findResult(ch.name);
      await waitFor(() => {
        const mark = document.querySelector("[role=option] mark");
        assert(mark != null);
        expect(showsAtCenter(mark)).toBe(true);
      });
    });

    it("should keep the facts in view under a long description in a short pane", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const lines = Array.from(
        { length: 8 },
        (_, i) => `Line ${i} of the ${tok} notes`,
      );
      const name = uniqueName("calc");
      await client.calculations.create({
        name,
        expression: "return 1",
        description: lines.join("\n"),
      });
      fireEvent.change(await openPalette(), { target: { value: tok } });
      await findResult(name);
      await waitFor(() => {
        const fact = document.querySelector(".console-code-preview");
        assert(fact != null);
        expect(showsAtCenter(fact)).toBe(true);
      });
    });

    it("should show the description only when the search does not match the handle", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const [byDescription, byBoth] = await client.channels.create([
        {
          name: uniqueName("pt"),
          dataType: DataType.FLOAT32,
          description: `Read for the ${tok} check`,
        },
        {
          name: uniqueName("pt"),
          handle: `${tok}_outlet`,
          dataType: DataType.FLOAT32,
          description: `Read for the ${tok} check`,
        },
      ]);
      fireEvent.change(await openPalette(), { target: { value: tok } });
      const described = await findResult(byDescription.name);
      const both = await findResult(byBoth.name);
      await waitFor(() => {
        expect(described.textContent).toContain(`\u2026for the ${tok} check`);
        expect(both.textContent).toContain(`${tok}_outlet`);
      });
      expect(both.textContent).not.toContain("check");
    });

    it("should count back the words of the match when no space comes before it", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const { byHandle } = await createChannels(
        client,
        tok,
        `wiring_harness_J12_pin_${tok}`,
      );
      fireEvent.change(await openPalette(), { target: { value: tok } });
      const described = await findResult(byHandle.name);
      await waitFor(() =>
        expect(described.textContent).toContain(`\u2026J12_pin_${tok}`),
      );
      expect(described.textContent).not.toContain("harness");
    });

    it("should show a handle that matches at its start whole", async () => {
      const { client } = await renderAppPalette();
      const tok = uniqueToken();
      const { byHandle } = await createChannels(client, tok, `${tok}_outlet`);
      fireEvent.change(await openPalette(), { target: { value: tok } });
      const described = await findResult(byHandle.name);
      await waitFor(() => expect(described.textContent).toContain(`${tok}_outlet`));
      expect(described.textContent).not.toContain("\u2026");
    });
  });
});
