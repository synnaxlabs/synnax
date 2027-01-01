// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  calculation,
  channel,
  DataType,
  panel,
  type resource,
  type Synnax,
  TimeSpan,
} from "@synnaxlabs/client";
import {
  createTestClient,
  holdRequests,
  newCalculatedChannel,
} from "@synnaxlabs/client/testutil";
import { computed } from "@synnaxlabs/lyra/styletest";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import {
  preloadOverview,
  renderOverview,
  type RenderOverviewOptions,
  startCalculationEdit,
} from "@/feature/channel/overview/testutil";
import {
  createInputs,
  getExpressionEditorURI,
  openPrimary,
  pickPrimary,
} from "@/platform/channel/testutil";
import type { RenderedResourceTab } from "@/platform/panel/testutil";
import { findOption } from "@/platform/picker/testutil";
import {
  createTestClientWithGrants,
  getBySelector,
  MONACO_TIMEOUT,
  resizePage,
} from "@/testutil";

const client = createTestClient();

/** The channels that the calculations of the primary input specs read. */
const inputs = await createInputs(client);

const expression = (): string => `return ${inputs.map(({ name }) => name).join(" + ")}`;

await preloadOverview();

const WINDOW_HELP = "Resets the value after this duration. Zero disables the reset.";
const RESET_HELP = "Resets the calculation when this boolean channel is triggered";
const PRIMARY_HELP =
  "Gives a result at each sample of this channel. Auto is right for most calculations.";

const createCalculated = async (expression = "return 2"): Promise<channel.Channel> =>
  await newCalculatedChannel(client, expression, uniqueName("calc"));

const createVirtual = async (dataType: DataType): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch").toLowerCase(),
    dataType,
    virtual: true,
  });

/** Reads the calculation of the channel from the Core, past the cache of the page. */
const stored = async ({
  payload: { calculation: key },
}: channel.Channel): Promise<calculation.Calculation> => {
  assertDefined(key, "the test user cannot retrieve the calculation");
  return await createTestClient().calculations.retrieve({ key });
};

const findSection = async (): Promise<HTMLElement> => {
  const header = await screen.findByRole("button", { name: "Calculation" });
  const box = header.closest<HTMLElement>(".console-section");
  assertDefined(box);
  return box;
};

const queryButton = (name: string): HTMLElement | null =>
  screen.queryByRole("button", { name });

const press = async (name: string): Promise<void> => {
  const button = await screen.findByRole("button", { name });
  await act(async () => fireEvent.click(button));
};

/** @returns the text of the expression while the section only shows it. */
const shownText = (): string | undefined =>
  document.querySelector(".console-code-preview pre")?.textContent;

const waitForShown = async (text: string): Promise<void> =>
  await waitFor(() => expect(shownText()).toBe(text), { timeout: MONACO_TIMEOUT });

const queryEditor = (): HTMLElement | null =>
  document.querySelector<HTMLElement>(".pluto-editor .view-lines");

const editor = (): HTMLElement => {
  const el = queryEditor();
  assertDefined(el, "expression editor not found");
  return el;
};

/** @returns the text in the editor. Monaco draws no-break spaces. */
const editedText = (): string => editor().textContent.replaceAll("\u00a0", " ");

/** Steps into the edit mode, and resolves once Monaco draws the expression. */
const startEdit = async (text: string): Promise<void> => {
  await startCalculationEdit();
  await waitFor(() => expect(editedText()).toBe(text), { timeout: MONACO_TIMEOUT });
};

/** Renders the page of the channel with its calculation in the edit mode. */
const renderEdit = async (
  ch: channel.Channel,
  options?: RenderOverviewOptions,
): Promise<RenderedResourceTab> => {
  const rendered = await renderOverview(ch.key, options);
  await startEdit((await stored(ch)).expression);
  return rendered;
};

/** Types text at the end of the expression. */
const append = async (text: string): Promise<void> => {
  const before = editedText();
  await userEvent.click(editor());
  await userEvent.keyboard(`{End}${text}`);
  await waitFor(() => expect(editedText()).toBe(`${before}${text}`));
};

/** @returns the line of the section with the name, or null when it shows none. */
const queryLine = (section: HTMLElement, name: string): HTMLElement | null =>
  within(section)
    .queryByText(name, { selector: ".console-record-page__field-name" })
    ?.closest<HTMLElement>(".console-record-page__field") ?? null;

const getLine = (section: HTMLElement, name: string): HTMLElement => {
  const line = queryLine(section, name);
  assertDefined(line, `no line ${name}`);
  return line;
};

describe("Channel.Overview calculation", { timeout: MONACO_TIMEOUT }, () => {
  describe("edit mode", () => {
    it("should start only from its button, and throw the edit away on Cancel", async () => {
      const ch = await createCalculated();
      await renderOverview(ch.key);
      await waitForShown("return 2");
      expect(queryEditor()).toBeNull();
      expect(queryButton("Save")).toBeNull();
      await startEdit("return 2");
      expect(queryButton("Edit calculation")).toBeNull();
      expect(shownText()).toBeUndefined();
      await append(" + 1");
      await press("Average");
      await press("Cancel");
      await waitForShown("return 2");
      expect(queryEditor()).toBeNull();
      expect(await stored(ch)).toMatchObject({ expression: "return 2" });
      await startEdit("return 2");
      expect(queryLine(await findSection(), "Window")).toBeNull();
    });

    it("should take the keyboard in the expression", async () => {
      const ch = await createCalculated();
      await renderEdit(ch);
      await waitFor(() =>
        expect(document.activeElement?.closest(".pluto-editor")).not.toBeNull(),
      );
    });

    it("should store the expression on Save, keep the name, and show the new text", async () => {
      const ch = await createCalculated();
      const { statuses } = await renderEdit(ch);
      await append(" + 1");
      expect(await stored(ch)).toMatchObject({ expression: "return 2" });
      await press("Save");
      await waitForShown("return 2 + 1");
      expect(queryEditor()).toBeNull();
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(statuses()).toEqual([]);
      expect(await stored(ch)).toMatchObject({ expression: "return 2 + 1" });
      expect((await createTestClient().channels.retrieve(ch.key)).name).toBe(ch.name);
    });

    it("should save on Mod+Enter in the expression, and add no line to it", async () => {
      const ch = await createCalculated();
      await renderEdit(ch);
      await append(" + 1");
      await userEvent.keyboard("{Control>}{Enter}{/Control}");
      await waitForShown("return 2 + 1");
      expect(await stored(ch)).toMatchObject({ expression: "return 2 + 1" });
    });

    it("should store an operation with its window and its reset channel, and show them", async () => {
      const ch = await createCalculated();
      const reset = await createVirtual(DataType.BOOLEAN);
      await renderEdit(ch);
      await press("Average");
      const section = await findSection();
      await userEvent.fill(
        within(getLine(section, "Window")).getByRole("textbox"),
        "5s",
      );
      await userEvent.keyboard("{Enter}");
      await press("Reset channel");
      const option = await findOption("channel", reset.name);
      await act(async () => fireEvent.click(option));
      await press("Save");
      await waitForShown("return 2");
      const [op] = (await stored(ch)).operations;
      expect(op).toMatchObject({ type: "avg", reset: reset.key });
      const shown = await findSection();
      const valueOf = (name: string): string | null =>
        getBySelector(getLine(shown, name), ".console-record-page__field-value")
          .textContent;
      expect(valueOf("Operation")).toBe("Average");
      expect(valueOf("Window")).toBe(TimeSpan.seconds(5).toString());
      await waitFor(() => expect(valueOf("Reset channel")).toBe(reset.name));
    });

    it("should offer a window and a reset channel only for an operation that keeps a value", async () => {
      await renderEdit(await createCalculated());
      const section = await findSection();
      for (const [name, keeps] of [
        ["Min", true],
        ["None", false],
        ["Max", true],
        ["Derivative", false],
        ["Average", true],
      ] as const) {
        await press(name);
        for (const line of ["Window", "Reset channel"])
          expect(queryLine(section, line) != null, `${line} of ${name}`).toBe(keeps);
      }
    });

    it("should show the error of a refused expression, keep its text, and store nothing", async () => {
      const ch = await createCalculated();
      const { statuses } = await renderEdit(ch);
      const missing = uniqueName("missing");
      await append(` + ${missing}`);
      await press("Save");
      await screen.findByText(new RegExp(`^Undefined symbol: ${missing}`));
      expect(editedText()).toBe(`return 2 + ${missing}`);
      expect(statuses().filter(({ variant }) => variant === "error")).toEqual([]);
      expect(await stored(ch)).toMatchObject({ expression: "return 2" });
    });

    it("should hold Cancel while the save is in flight", async () => {
      const ch = await createCalculated();
      const as = createTestClient();
      await renderEdit(ch, { as });
      await append(" + 1");
      const { release, sent } = holdRequests(as, "/calculation/dispatch");
      await press("Save");
      await waitFor(() => expect(sent()).toBe(1));
      const cancel = screen.getByRole("button", { name: "Cancel" });
      expect(cancel).toHaveAttribute("aria-disabled", "true");
      fireEvent.click(cancel);
      expect(editedText()).toBe("return 2 + 1");
      release();
      await waitFor(() => expect(shownText()).toBe("return 2 + 1"));
      expect(await stored(ch)).toMatchObject({ expression: "return 2 + 1" });
    });

    it("should show a failure that names no field beside Cancel, and keep the text", async () => {
      const ch = await createCalculated();
      await renderEdit(ch, { as: client });
      await append(" + 1");
      const dispatch = vi
        .spyOn(client.calculations, "dispatch")
        .mockRejectedValueOnce(new Error("no answer"));
      onTestFinished(() => dispatch.mockRestore());
      await press("Save");
      const failure = await within(await findSection()).findByText(
        "Failed to update calculated channel",
      );
      const cancel = screen.getByRole("button", { name: "Cancel" });
      const [left, right] = [failure, cancel].map((e) => e.getBoundingClientRect());
      expect(left.right).toBeLessThanOrEqual(right.left);
      expect(left.bottom).toBeGreaterThan(right.top);
      expect(editedText()).toBe("return 2 + 1");
      await press("Save");
      await waitForShown("return 2 + 1");
      expect(await stored(ch)).toMatchObject({ expression: "return 2 + 1" });
    });

    it("should open the expression at its channel", async () => {
      const ch = await createCalculated();
      await renderEdit(ch);
      expect(getExpressionEditorURI()).toMatch(
        new RegExp(`^arc://block/channel:${ch.key}/[^/#]+#`),
      );
    });

    it("should keep the edit while its section is collapsed", async () => {
      const ch = await createCalculated();
      await renderEdit(ch);
      await append(" + 1");
      await press("Average");
      await press("Calculation");
      expect(queryEditor()).toBeNull();
      await press("Calculation");
      await waitFor(() => expect(editedText()).toBe("return 2 + 1"), {
        timeout: MONACO_TIMEOUT,
      });
      await press("Save");
      await waitForShown("return 2 + 1");
      expect((await stored(ch)).operations).toMatchObject([{ type: "avg" }]);
    });

    it("should end when the tab changes to another channel", async () => {
      const [a, b] = [await createCalculated(), await createCalculated("return 3")];
      const { setTabResource } = await renderEdit(a);
      await append(" + 1");
      await setTabResource(channel.resourceID(b.key));
      await waitForShown("return 3");
      expect(queryEditor()).toBeNull();
      expect(await stored(b)).toMatchObject({ expression: "return 3" });
    });
  });

  describe("a change by another client during the edit", () => {
    const setExpression = async (
      { payload: { calculation: key } }: channel.Channel,
      expression: string,
    ): Promise<void> => {
      assertDefined(key, "the test user cannot retrieve the calculation");
      await createTestClient().calculations.setExpression(key, expression);
    };

    it("should show in an expression that the user left alone", async () => {
      const ch = await createCalculated();
      await renderEdit(ch);
      await setExpression(ch, "return 5");
      await waitFor(() => expect(editedText()).toBe("return 5"));
    });

    it("should lose to the text of the user on Save", async () => {
      const ch = await createCalculated();
      await renderEdit(ch);
      await append(" + 1");
      await setExpression(ch, "return 5");
      await press("Save");
      await waitForShown("return 2 + 1");
      expect(await stored(ch)).toMatchObject({ expression: "return 2 + 1" });
    });

    it("should refuse a Save that names a channel by its old name, and keep the text", async () => {
      const input = await createVirtual(DataType.FLOAT32);
      const ch = await createCalculated(`return ${input.name} * 2`);
      await renderEdit(ch);
      await append(" + 1");
      const renamed = uniqueName("renamed").toLowerCase();
      await createTestClient().channels.rename(input.key, renamed);
      const following = { expression: `return ${renamed} * 2` };
      await waitFor(async () => expect(await stored(ch)).toMatchObject(following));
      await press("Save");
      await screen.findByText(new RegExp(`^Undefined symbol: ${input.name}`));
      expect(editedText()).toBe(`return ${input.name} * 2 + 1`);
      expect(await stored(ch)).toMatchObject(following);
    });
  });

  it("should name a reset channel that the Core deleted as deleted", async () => {
    const reset = await createVirtual(DataType.BOOLEAN);
    const { output } = await client.calculations.create({
      name: uniqueName("calc"),
      expression: "return 2",
      operations: [{ type: "avg", reset: reset.key }],
    });
    await renderOverview(output);
    const line = getLine(await findSection(), "Reset channel");
    await within(line).findByText(reset.name);
    await client.channels.delete(reset.key);
    await within(line).findByText("Deleted channel");
  });

  describe("primary input", () => {
    const create = async (primary?: channel.Channel): Promise<channel.Channel> => {
      const [first, second] = inputs;
      const { output } = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${first.name} + ${second.name}`,
        primary: primary?.key,
      });
      return await client.channels.retrieve(output);
    };

    const line = async (): Promise<HTMLElement> =>
      getLine(await findSection(), "Primary input");

    it("should show a line only for a calculation that names one", async () => {
      await renderOverview((await create()).key);
      await waitForShown(expression());
      expect(queryLine(await findSection(), "Primary input")).toBeNull();
      cleanup();
      await renderOverview((await create(inputs[1])).key);
      await within(await line()).findByText(inputs[1].name);
    });

    it("should show that the channel of the line was deleted", async () => {
      const input = await client.channels.create({
        name: uniqueName("gone").toLowerCase(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const { output } = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${input.name}`,
        primary: input.key,
      });
      await client.channels.delete(input.key);
      await renderOverview(output);
      await within(await line()).findByText("Deleted channel");
    });

    it("should show Auto in the edit mode of a calculation that names none", async () => {
      await renderEdit(await create());
      await within(await line()).findByText("Auto");
    });

    it("should change nothing before Save, then store and show the choice", async () => {
      const [first, second] = inputs;
      const ch = await create(first);
      await renderEdit(ch);
      await pickPrimary(first.name, second.name);
      expect((await stored(ch)).primary).toBe(first.key);
      await press("Save");
      await waitForShown(expression());
      await within(await line()).findByText(second.name);
      expect((await stored(ch)).primary).toBe(second.key);
    });

    it("should remove the primary input when the user picks Auto", async () => {
      const ch = await create(inputs[0]);
      await renderEdit(ch);
      await openPrimary(inputs[0].name);
      fireEvent.click(await screen.findByRole("option", { name: /^Auto/ }));
      await within(await line()).findByText("Auto");
      await press("Save");
      await waitForShown(expression());
      expect(queryLine(await findSection(), "Primary input")).toBeNull();
      expect((await stored(ch)).primary).toBeUndefined();
    });

    it("should show a refusal of the Core under the input", async () => {
      const [untimed] = inputs;
      const timed = await client.channels.create({
        name: uniqueName("timed").toLowerCase(),
        dataType: DataType.FLOAT32,
      });
      const { output } = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${untimed.name} + ${timed.name}`,
      });
      await renderEdit(await client.channels.retrieve(output));
      await pickPrimary("Auto", untimed.name);
      await press("Save");
      const error = await within(await line()).findByText(/has no stored timestamps/);
      const [message, input] = [
        error,
        within(await line()).getByRole("button", { name: /^Primary input/ }),
      ].map((el) => el.getBoundingClientRect());
      expect(message.top).toBeGreaterThanOrEqual(input.bottom);
      expect(message.left).toBeGreaterThanOrEqual(input.left);
    });
  });

  describe("an input with a new unit", () => {
    it("should take the numbers to be in the new unit only on Save", async () => {
      const input = await client.channels.create({
        name: uniqueName("pressure").toLowerCase(),
        dataType: DataType.FLOAT32,
        virtual: true,
        unit: "psi",
      });
      const ch = await createCalculated(`return ${input.name} + 50`);
      const before = await stored(ch);
      await client.channels.dispatch(input.key, [channel.setUnit({ unit: "bar" })]);
      await waitFor(async () => expect((await stored(ch)).units).toHaveLength(1));
      await renderEdit(ch);
      await screen.findByText(
        `Numbers for ${input.name} are in psi. The channel is in bar now.`,
      );
      await press("Use bar");
      await waitFor(() => expect(screen.queryByText(/^Numbers for/)).toBeNull());
      expect((await stored(ch)).units).toHaveLength(1);
      await press("Save");
      await waitForShown(before.expression);
      expect((await stored(ch)).units).toEqual([]);
    });
  });

  describe("access", () => {
    /** @returns a client whose user may open the page, and update the objects. */
    const createUser = async (...update: resource.ID[]): Promise<Synnax> =>
      await createTestClientWithGrants(client, {
        retrieve: [
          channel.TYPE_RESOURCE_ID,
          calculation.TYPE_RESOURCE_ID,
          panel.TYPE_RESOURCE_ID,
        ],
        update,
      });

    it("should offer no edit to a user who may update the channel but not its calculation", async () => {
      const ch = await createCalculated();
      const as = await createUser(channel.TYPE_RESOURCE_ID);
      await renderOverview(ch.key, { as });
      await waitForShown("return 2");
      expect(await screen.findByRole("textbox", { name: "Name" })).toBeEnabled();
      expect(queryButton("Edit calculation")).toBeNull();
    });

    it("should save the edit of a user who may update only the calculation", async () => {
      const ch = await createCalculated();
      const as = await createUser(calculation.TYPE_RESOURCE_ID);
      await renderEdit(ch, { as });
      await append(" + 1");
      await press("Save");
      await waitForShown("return 2 + 1");
      expect(await stored(ch)).toMatchObject({ expression: "return 2 + 1" });
    });
  });

  describe("look", () => {
    /** A width of the tab for each layout of the lines. */
    const WIDTHS = [1280, 640, 400];

    /** @returns the boxes on screen of the elements. */
    const boxes = (...elements: Element[]): DOMRect[] =>
      elements.map((el) => el.getBoundingClientRect());

    it.each(WIDTHS)(
      "should put Cancel and Save below the fields, up to the right edge of the code, at %i",
      async (width) => {
        await renderEdit(await createCalculated(), { width });
        await press("Average");
        const section = await findSection();
        const [cancel, save, code, last] = boxes(
          screen.getByRole("button", { name: "Cancel" }),
          screen.getByRole("button", { name: /^Save/ }),
          getBySelector(section, ".pluto-editor"),
          getLine(section, "Primary input"),
        );
        expect(cancel.top).toBeGreaterThanOrEqual(last.bottom);
        expect(save.top).toBeGreaterThanOrEqual(last.bottom);
        expect(cancel.right).toBeLessThanOrEqual(save.left);
        expect(save.right).toBeCloseTo(code.right, 0);
      },
    );

    it.each(WIDTHS)(
      "should put a help text right under its input at %i",
      async (width) => {
        await renderEdit(await createCalculated(), { width });
        await press("Average");
        const section = await findSection();
        const [window, windowHelp, reset, resetHelp, primary, primaryHelp] = boxes(
          within(getLine(section, "Window")).getByRole("textbox"),
          screen.getByText(WINDOW_HELP),
          screen.getByRole("button", { name: "Reset channel" }),
          screen.getByText(RESET_HELP),
          within(getLine(section, "Primary input")).getByRole("button"),
          screen.getByText(PRIMARY_HELP),
        );
        for (const [input, help] of [
          [window, windowHelp],
          [reset, resetHelp],
          [primary, primaryHelp],
        ]) {
          expect(help.top).toBeGreaterThanOrEqual(input.bottom);
          expect(help.top - input.bottom).toBeLessThan(help.height);
          expect(help.left).toBeGreaterThanOrEqual(input.left);
          expect(help.left - input.left).toBeLessThan(input.height);
        }
      },
    );

    it.each(WIDTHS)(
      "should put the primary input below the reset channel, in its column, at %i",
      async (width) => {
        await renderEdit(await createCalculated(), { width });
        await press("Average");
        const section = await findSection();
        const [reset, primary] = ["Reset channel", "Primary input"].map((name) => {
          const line = getLine(section, name);
          const [box, title, input] = boxes(
            line,
            within(line).getByText(name, {
              selector: ".console-record-page__field-name",
            }),
            within(line).getByRole("button", { name: new RegExp(`^${name}`) }),
          );
          return { box, title, input };
        });
        expect(primary.box.top).toBeGreaterThanOrEqual(reset.box.bottom);
        expect(primary.title.left).toBeCloseTo(reset.title.left, 1);
        expect(primary.input.left).toBeCloseTo(reset.input.left, 1);
        expect(primary.input.width).toBeCloseTo(reset.input.width, 1);
        expect(primary.input.height).toBeCloseTo(reset.input.height, 1);
        expect(primary.input.top - primary.box.top).toBeCloseTo(
          reset.input.top - reset.box.top,
          1,
        );
      },
    );

    it.each([320, 260])(
      "should keep each input inside a narrow section, at %i",
      async (width) => {
        await renderEdit(await createCalculated(), { width });
        await press("Average");
        const section = await findSection();
        const [{ right }] = boxes(section);
        for (const name of ["Operation", "Window", "Reset channel", "Primary input"]) {
          const inputs = getLine(section, name).querySelectorAll("button, input");
          expect(inputs.length).toBeGreaterThan(0);
          for (const box of boxes(...inputs))
            expect(box.right, name).toBeLessThanOrEqual(right);
        }
      },
    );

    it("should show no background on a line under the pointer", async () => {
      await renderEdit(await createCalculated());
      await press("Average");
      const expectPlain = async (name: string): Promise<void> => {
        const line = getLine(await findSection(), name);
        const idle = computed(line, "background-color");
        await userEvent.hover(line);
        expect(line.matches(":hover")).toBe(true);
        expect(computed(line, "background-color")).toBe(idle);
      };
      for (const name of ["Operation", "Window", "Reset channel", "Primary input"])
        await expectPlain(name);
      await press("Save");
      await waitForShown("return 2");
      await expectPlain("Operation");
    });

    it("should keep the expression in its place when the edit mode starts", async () => {
      await resizePage(1280, 900);
      const ch = await createCalculated();
      await renderOverview(ch.key);
      await waitForShown("return 2");
      const shown = getBySelector(document.body, ".console-code-preview pre");
      const [text] = boxes(shown);
      const [typeface] = computed(shown, "font-family").split(",");
      await startEdit("return 2");
      const edited = getBySelector(document.body, ".pluto-editor .view-line");
      const [line] = boxes(edited);
      expect(computed(edited, "font-family")).toContain(typeface);
      expect(line.left).toBeCloseTo(text.left, 0);
      expect(line.top).toBeCloseTo(text.top, 0);
      expect(line.height).toBeCloseTo(text.height, 0);
    });

    /** @returns the box on screen of the last character of the element. */
    const lastCharacter = (el: Element): DOMRect => {
      const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      let last: Text | null = null;
      while (walker.nextNode() != null) last = walker.currentNode as Text;
      assertDefined(last, "the element shows no text");
      const range = document.createRange();
      range.setStart(last, last.length - 1);
      range.setEnd(last, last.length);
      return range.getBoundingClientRect();
    };

    // Monaco keeps two pixels free at the end of a line, so it breaks before a word
    // that only just fits in the plain view. No word does at these widths, whatever the
    // width of a character on the system.
    it.each([640, 384])(
      "should break a long line where the plain view breaks it, at %i",
      async (width) => {
        const terms = Array.from({ length: 40 }, (_, i) => `(${i + 10} * 0.25)`);
        const long = `return ${terms.join(" + ")}`;
        const ch = await newCalculatedChannel(client, long, uniqueName("calc"));
        await renderOverview(ch.key, { width });
        await waitForShown(long);
        const pre = getBySelector(document.body, ".console-code-preview pre");
        const shown = lastCharacter(pre);
        const [box] = boxes(getBySelector(document.body, ".console-code-preview"));
        await startEdit(long);
        const lines = [...editor().querySelectorAll(".view-line")].sort(
          (a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top,
        );
        const edited = lastCharacter(lines[lines.length - 1]);
        const [frame] = boxes(getBySelector(document.body, ".pluto-editor"));
        expect(lines.length).toBeGreaterThan(1);
        expect(edited.left).toBeCloseTo(shown.left, 0);
        expect(Math.abs(edited.top - shown.top)).toBeLessThan(shown.height / 4);
        expect(Math.abs(frame.height - box.height)).toBeLessThan(shown.height / 4);
      },
    );
  });
});
