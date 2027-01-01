// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, enumeration, type group, schematic } from "@synnaxlabs/client";
import { createTestClient, holdRequests } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { Status } from "@synnaxlabs/lyra/status";
import { dropHighlight, scrollGaps } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { theming } from "@synnaxlabs/pluto/ether";
import { color, type runtime } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, type PropsWithChildren, type ReactElement } from "react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, server, userEvent } from "vitest/browser";

import { Schematic } from "@/feature/schematic";
import {
  client,
  createSymbolPayload,
  getInspector,
  getInspectorSection,
  getListItem,
  getListOf,
  getOverlayHandles,
  getPaintHex,
  getPreviewHitBoxes,
  getPreviewShape,
  getPreviewTransformWrapper,
  getStateStrip,
  getTreeItem,
  isShapeHovered,
  isShapeMarked,
  SYMBOL_FILE_DROP_PROMPT,
  symbolNames,
} from "@/feature/schematic/testutil";
import { Command } from "@/platform/command";
import {
  createFile,
  fakeFileEntry,
  FileDragSource,
  fireFileDrop,
  startFileDrag,
} from "@/platform/fs/testutil";
import {
  findButton,
  findLastButton,
  pressSubmit,
  renderModalOpener,
} from "@/platform/modals/testutil";
import {
  awaitTextEditingElement,
  CaptureStatuses,
  commitTextEdit,
  createConsoleWrapper,
  dragHandle,
  fakePickedFile,
  getIconButton,
  interceptFilePicker,
  openContextMenu,
  openSubmenu,
  pickOption,
  queryIcon,
} from "@/testutil";

afterEach(() => {
  vi.restoreAllMocks();
});

// A shapeless SVG exercises the production load path.
const SHAPELESS_SVG =
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><g id="grp"></g></svg>';

// Presses a key as a keyboard types it, with its character and its code.
const pressKey = (key: string, code: string, init: KeyboardEventInit = {}): void => {
  const target = document.activeElement ?? document.body;
  fireEvent.keyDown(target, { key, code, ...init });
  fireEvent.keyUp(target, { key, code, ...init });
};

// pressGroup presses Control+G, which makes a part of the selected shapes.
const pressGroup = (): void => pressKey("g", "KeyG", { ctrlKey: true });

// keepNewName waits for the rename that a new part or state starts, then ends it with
// the name unchanged. A test that closes the editor first leaves the rename retrying,
// and it fails with a console error in a later test.
const keepNewName = async (): Promise<void> => {
  const name = await awaitTextEditingElement();
  commitTextEdit(name, name.textContent);
};

const createParentGroup = async (): Promise<group.Group> =>
  await client.groups.create({
    scope: "schematic_symbol",
    name: uniqueName("edit_grp"),
  });

// The keys of the editor's commands: the diagram's zoom, and group to make a part.
const BINDINGS = Command.createBindings(Schematic.CANVAS_COMMANDS);

// The one symbol that a spec saved in its group.
const retrieveCreated = async (grp: group.Group): Promise<schematic.symbol.Symbol> => {
  const [created] = await client.schematics.symbols.retrieve({ groups: [grp.key] });
  assertDefined(created);
  return created;
};

interface OpenCreateModalParams {
  extra?: ReactElement;
}

const openCreateModal = async ({ extra }: OpenCreateModalParams = {}) => {
  const grp = await createParentGroup();
  const picker = interceptFilePicker();
  const handle = await renderModalOpener(
    Schematic.Symbol.Edit.useModal,
    [{ group: grp.key }],
    { client, additionalRegistry: theming.REGISTRY, extra, bindings: BINDINGS },
  );
  return { grp, picker, handle };
};

const pickFile = async (
  picker: ReturnType<typeof interceptFilePicker>,
  filename: string,
  contents: string,
) => {
  fireEvent.click(await screen.findByRole("button", { name: "Select file" }));
  await waitFor(() => expect(picker.lastInput()).toBeDefined());
  picker.selectFiles([fakePickedFile(filename, contents)]);
};

const loadSVG = async (
  picker: ReturnType<typeof interceptFilePicker>,
  filename = "flow_meter.svg",
  contents = SHAPELESS_SVG,
) => {
  await pickFile(picker, filename, contents);
  await screen.findByText("Parts");
};

// zoomOf reads the zoom of the preview from the transform of its wrapper.
const zoomOf = (wrapper: HTMLElement): number => {
  const match = /scale\(([\d.]+)\)/.exec(wrapper.style.transform);
  assertDefined(match, "the preview has no zoom");
  return Number(match[1]);
};

// fitViewport sizes the viewport so the editor fits it until the test ends. A smaller
// viewport squeezes the preview, so a fit or a pointer has no room.
const fitViewport = async (): Promise<void> => {
  const { width, height } = server.config.browser.viewport;
  onTestFinished(async () => await page.viewport(width, height));
  await page.viewport(1300, 900);
};

// fitZoom waits for the preview to fit its drawing on open, and returns the zoom. No
// drawing of this spec fits at exactly 100%. Call fitViewport before the editor opens.
const fitZoom = async (container: ParentNode = document.body): Promise<number> => {
  const wrapper = getPreviewTransformWrapper(container);
  await waitFor(() => expect(zoomOf(wrapper)).not.toBe(1));
  return zoomOf(wrapper);
};

// percent is the zoom as the preview shows it.
const percent = (zoom: number): string => `${Math.round(zoom * 100)}%`;

const ZOOM_STEP = 1.2;

const findNameInput = (): HTMLInputElement =>
  screen.getByLabelText<HTMLInputElement>("Symbol name");

// expectWhole waits for the inspector of the whole drawing.
const expectWhole = async (): Promise<void> => {
  await screen.findByLabelText("Symbol name");
};

// expectPart waits for the inspector of the part with name.
const expectPart = async (name: string): Promise<void> =>
  await waitFor(() =>
    expect(screen.getByLabelText<HTMLInputElement>("Part name").value).toBe(name),
  );

// expectHeading waits for the inspector of a state, command, handle, or selection.
const expectHeading = async (name: string): Promise<HTMLElement> =>
  await within(getInspector()).findByRole("heading", { name });

// openSelect opens the select whose name starts with label, and returns its options.
const openSelect = async (label: string, container: HTMLElement = document.body) => {
  await waitFor(() => expect(screen.queryByRole("listbox")).toBeNull());
  fireEvent.click(
    await within(container).findByRole("button", { name: new RegExp(`^${label}`) }),
  );
  return within(await screen.findByRole("listbox"));
};

const pick = async (
  label: string,
  option: string,
  container: HTMLElement = document.body,
): Promise<void> => {
  fireEvent.click(
    (await openSelect(label, container)).getByRole("option", { name: option }),
  );
};

const closeSelect = (): void => {
  fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
  fireEvent.keyUp(document.body, { key: "Escape", code: "Escape" });
};

// names returns the names of the options in an open select, in order.
const names = (options: ReturnType<typeof within>): Array<string | null> =>
  options.getAllByRole("option").map((o: HTMLElement) => o.textContent);

const disabled = (el: HTMLElement): boolean =>
  el.getAttribute("aria-disabled") === "true";

const pressed = (el: HTMLElement): boolean =>
  el.getAttribute("aria-pressed") === "true";

const TABS = { part: "Drawing", handle: "Drawing", state: "Data", command: "Data" };

const showTab = (name: string): void => {
  fireEvent.click(screen.getByRole("tab", { name }));
};

// addItem adds an item with the add button of its list, in the tab that holds it.
const addItem = (noun: keyof typeof TABS): void => {
  showTab(TABS[noun]);
  fireEvent.click(
    within(screen.getByRole("tabpanel")).getByRole("button", { name: `Add ${noun}` }),
  );
};

const selectTreeItem = async (name: string): Promise<void> => {
  fireEvent.click(await waitFor(() => getTreeItem(name)));
};

const selectListItem = async (name: string): Promise<void> => {
  fireEvent.click(await waitFor(() => getListItem(name)));
};

// pointAt moves the pointer to the center of el, in the page. A Playwright pointer
// command waits for WebKit to draw a frame, which it can hold for longer than the spec
// timeout.
const pointAt = (el: HTMLElement): void => {
  const box = el.getBoundingClientRect();
  fireEvent.pointerMove(el, {
    clientX: box.left + box.width / 2,
    clientY: box.top + box.height / 2,
  });
};

// pointClick moves the pointer onto el and clicks it, in the page.
const pointClick = (el: HTMLElement): void => {
  pointAt(el);
  fireEvent.click(el);
};

// focusClick clicks item in the page and focuses the list or tree that holds it, as a
// pointer does.
const focusClick = (item: HTMLElement): void => {
  const holder = item.closest<HTMLElement>("[tabindex]");
  assertDefined(holder, "the item is in no focusable list or tree");
  pointAt(item);
  holder.focus();
  fireEvent.click(item);
};

// getChoice returns the button of name in the buttons labeled group.
const getChoice = (group: string, name: string): HTMLElement =>
  within(screen.getByLabelText(group)).getByRole("button", { name });

// getStripValue returns the button of the strip that edits value, or every value.
const getStripValue = async (value: string): Promise<HTMLElement> =>
  await within(screen.getByLabelText("Edit state")).findByRole("button", {
    name: value,
  });

const pickValue = async (value: string): Promise<void> => {
  fireEvent.click(await getStripValue(value));
};

const pickState = async (state: string): Promise<void> =>
  await pick("State", state, getStateStrip());

const getPaint = (label: string): HTMLElement =>
  within(getInspector()).getByRole("button", { name: label });

// openPaint opens the paint of label, and returns its dialog.
const openPaint = async (label: string) => {
  fireEvent.click(getPaint(label));
  return within(await screen.findByRole("dialog", { name: `Options for ${label}` }));
};

const getCheckbox = (label: string): HTMLInputElement =>
  within(getInspector()).getByRole<HTMLInputElement>("checkbox", { name: label });

// findPartAction opens the menu in the header of the inspector of a part, and returns
// the item of name.
const findPartAction = async (name: string): Promise<HTMLElement> => {
  fireEvent.click(within(getInspector()).getByRole("button", { name: "More" }));
  const menu = await screen.findByRole("dialog", { name: "Part actions" });
  return await within(menu).findByRole("menuitem", { name });
};

describe("Schematic.Symbol.Edit.useModal", () => {
  describe("create mode", () => {
    it("loads a picked SVG, names the symbol after the file, and shows its lists", async () => {
      const { picker } = await openCreateModal();
      await loadSVG(picker);
      await waitFor(() => expect(findNameInput().value).toBe("Flow Meter"));
      const drawing = within(screen.getByRole("tabpanel"));
      expect(drawing.getByRole("button", { name: "Add part" })).toBeDefined();
      expect(drawing.getByRole("button", { name: "Add handle" })).toBeDefined();
      expect(screen.getByLabelText("Scale")).toBeDefined();
      expect(screen.getByText("Scale stroke")).toBeDefined();
      showTab("Data");
      const data = within(screen.getByRole("tabpanel"));
      expect(data.getByRole("button", { name: "Add state" })).toBeDefined();
      expect(data.getByRole("button", { name: "Add command" })).toBeDefined();
    });

    it.each([
      ["notes.txt", SHAPELESS_SVG, "The file is not an SVG."],
      ["empty.svg", "", "The file is empty."],
    ])("reports %s, which it cannot read, by its name", async (name, contents, why) => {
      let statuses: Status.NotificationSpec[] = [];
      const { picker } = await openCreateModal({
        extra: createElement(CaptureStatuses, { onStatuses: (s) => (statuses = s) }),
      });
      await pickFile(picker, name, contents);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            variant: "error",
            name,
            message: "Failed to read file",
            description: why,
          }),
        ),
      );
    });

    it("creates the symbol under the parent group on save", async () => {
      const { grp, picker } = await openCreateModal();
      await loadSVG(picker);
      const name = uniqueName("created_symbol");
      fireEvent.change(findNameInput(), { target: { value: name } });
      fireEvent.click(findButton("Create"));
      await waitFor(async () => expect(await symbolNames(grp.key)).toContain(name));
      await waitFor(() =>
        expect(screen.queryByText(SYMBOL_FILE_DROP_PROMPT)).toBeNull(),
      );
    });

    it("creates the symbol on the shortcut its footer advertises", async () => {
      const { grp, picker } = await openCreateModal();
      await loadSVG(picker);
      const name = uniqueName("triggered_symbol");
      fireEvent.change(findNameInput(), { target: { value: name } });
      pressSubmit();
      await waitFor(async () => expect(await symbolNames(grp.key)).toContain(name));
    });

    it("saves a scale drag at a whole percent", async () => {
      const { grp, picker } = await openCreateModal();
      await loadSVG(picker);
      fireEvent.change(findNameInput(), {
        target: { value: uniqueName("scaled_symbol") },
      });
      const scale = screen.getByLabelText<HTMLInputElement>("Scale");
      // Past the 15 px threshold, the scale changes by half a percent per pixel.
      const { release } = dragHandle(scale, 15 + 7);
      await waitFor(() => expect(scale.value).toBe("104"));
      release();
      fireEvent.click(findButton("Create"));
      await waitFor(async () => {
        const created = await retrieveCreated(grp);
        expect(created.data.scale).toBe(1.04);
      });
    });

    it("adds a part with no shapes and selects it", async () => {
      const { picker } = await openCreateModal();
      await loadSVG(picker);
      addItem("part");
      await keepNewName();
      await expectPart("Part 1");
      expect(within(getInspector()).getByText("0 shapes")).toBeDefined();
      expect(getTreeItem("Part 1").getAttribute("aria-selected")).toBe("true");
    });

    it("saves a part stroke picked in the inspector", async () => {
      const { grp, picker } = await openCreateModal();
      await loadSVG(picker);
      fireEvent.change(findNameInput(), {
        target: { value: uniqueName("colored_symbol") },
      });
      addItem("part");
      await keepNewName();
      await expectPart("Part 1");
      fireEvent.click(
        (await openPaint("Stroke")).getByRole("menuitem", { name: "Color" }),
      );
      fireEvent.change(await screen.findByLabelText("Hex"), {
        target: { value: "ff0000" },
      });
      fireEvent.click(findButton("Create"));
      await waitFor(async () => {
        const created = await retrieveCreated(grp);
        const part = created.data.parts[0].key;
        const look = created.data.looks.find((l) => l.part === part);
        expect(look?.when).toBeUndefined();
        expect(look?.stroke).toEqual({
          type: "color",
          value: { type: "fixed", value: color.construct("#ff0000") },
        });
      });
    });

    it("saves the node color as the fill of the whole drawing", async () => {
      const { grp, picker } = await openCreateModal();
      await loadSVG(picker);
      expect(
        await within(getInspector()).findByText("Whole drawing · Every shape"),
      ).toBeDefined();
      const paints = await openPaint("Fill");
      expect(disabled(paints.getByRole("menuitem", { name: "State color" }))).toBe(
        true,
      );
      expect(disabled(paints.getByRole("menuitem", { name: "Contrast" }))).toBe(true);
      fireEvent.click(paints.getByRole("menuitem", { name: "Node color" }));
      fireEvent.change(findNameInput(), {
        target: { value: uniqueName("node_colored_symbol") },
      });
      fireEvent.click(findButton("Create"));
      await waitFor(async () => {
        const created = await retrieveCreated(grp);
        expect(created.data.looks).toEqual([
          { key: expect.any(String), fill: { type: "node" } },
        ]);
      });
    });

    it("saves a gray of the theme as the stroke of the whole drawing", async () => {
      const { grp, picker } = await openCreateModal();
      await loadSVG(picker);
      expect(
        await within(getInspector()).findByText("Whole drawing · Every shape"),
      ).toBeDefined();
      fireEvent.click(
        (await openPaint("Stroke")).getByRole("menuitem", { name: "Theme gray" }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: "Rest" }));
      fireEvent.change(findNameInput(), {
        target: { value: uniqueName("theme_gray_symbol") },
      });
      fireEvent.click(findButton("Create"));
      await waitFor(async () => {
        const created = await retrieveCreated(grp);
        expect(created.data.looks).toEqual([
          { key: expect.any(String), stroke: { type: "theme", role: "rest" } },
        ]);
      });
    });

    // createWithPart opens the editor on a new drawing with one new part, Part 1. The
    // name of the symbol sits in the inspector of the whole drawing, so it goes first.
    const createWithPart = async () => {
      const { grp, picker } = await openCreateModal();
      await loadSVG(picker);
      fireEvent.change(findNameInput(), {
        target: { value: uniqueName("moving_symbol") },
      });
      addItem("part");
      await keepNewName();
      await expectPart("Part 1");
      return grp;
    };

    const savedLooks = async (grp: group.Group) => {
      const created = await retrieveCreated(grp);
      const part = created.data.parts[0].key;
      return created.data.looks.filter((l) => l.part === part);
    };

    it("saves a hidden part that blinks", async () => {
      const grp = await createWithPart();
      fireEvent.click(getCheckbox("Visible"));
      fireEvent.click(getCheckbox("Blink"));
      fireEvent.click(findButton("Create"));
      await waitFor(async () =>
        expect(await savedLooks(grp)).toEqual([
          expect.objectContaining({ hidden: true, blink: { period: 1e9 } }),
        ]),
      );
    });

    it("saves a spin at the rate that its field shows whole", async () => {
      const grp = await createWithPart();
      fireEvent.click(getChoice("Motion", "Spin"));
      const rate = await screen.findByLabelText<HTMLInputElement>("Motion rate");
      expect(rate.value).toBe("0.5");
      expect(rate.classList.contains("lyra--cut")).toBe(false);
      fireEvent.change(rate, { target: { value: "2" } });
      fireEvent.blur(rate);
      fireEvent.click(findButton("Create"));
      await waitFor(async () =>
        expect(await savedLooks(grp)).toEqual([
          expect.objectContaining({ motion: { type: "spin", rate: 2 } }),
        ]),
      );
    });

    it("keeps the rate when a spin turns into a flow", async () => {
      const grp = await createWithPart();
      fireEvent.click(getChoice("Motion", "Spin"));
      const rate = await screen.findByLabelText<HTMLInputElement>("Motion rate");
      fireEvent.change(rate, { target: { value: "2" } });
      fireEvent.blur(rate);
      fireEvent.click(getChoice("Motion", "Flow"));
      fireEvent.click(findButton("Create"));
      await waitFor(async () =>
        expect(await savedLooks(grp)).toEqual([
          expect.objectContaining({ motion: { type: "flow", rate: 2 } }),
        ]),
      );
    });

    it("saves a spin at a negative rate", async () => {
      const grp = await createWithPart();
      fireEvent.click(getChoice("Motion", "Spin"));
      const rate = await screen.findByLabelText<HTMLInputElement>("Motion rate");
      fireEvent.change(rate, { target: { value: "-1" } });
      fireEvent.blur(rate);
      fireEvent.click(findButton("Create"));
      await waitFor(async () =>
        expect(await savedLooks(grp)).toEqual([
          expect.objectContaining({ motion: { type: "spin", rate: -1 } }),
        ]),
      );
    });

    it("adds a placeable handle at the symbol center", async () => {
      const { picker, handle } = await openCreateModal();
      await loadSVG(picker);
      addItem("handle");
      expect(await expectHeading("Handle 1")).toBeDefined();
      expect(screen.getByText("50% across, 50% down")).toBeDefined();
      const [overlay] = getOverlayHandles(handle.baseElement, "left");
      expect(overlay.style.left).toBe("50%");
      expect(overlay.style.top).toBe("50%");
    });

    it("zooms the preview with the zoom keys of a schematic", async () => {
      await fitViewport();
      const { picker } = await openCreateModal();
      await loadSVG(picker);
      const fit = await fitZoom();
      // A fit can sit at the most zoom, so the keys zoom out first.
      pressKey("-", "Minus", { ctrlKey: true });
      expect(await screen.findByText(percent(fit / ZOOM_STEP))).toBeDefined();
      pressKey("=", "Equal", { ctrlKey: true });
      expect(await screen.findByText(percent(fit))).toBeDefined();
      pressKey("-", "Minus", { ctrlKey: true });
      expect(await screen.findByText(percent(fit / ZOOM_STEP))).toBeDefined();
      pressKey("!", "Digit1", { shiftKey: true });
      expect(await screen.findByText(percent(fit))).toBeDefined();
    });

    it("should step the zoom on each repeat of a held zoom key", async () => {
      await fitViewport();
      const { picker } = await openCreateModal();
      await loadSVG(picker);
      const fit = await fitZoom();
      const target = document.activeElement ?? document.body;
      const press = { key: "-", code: "Minus", ctrlKey: true };
      fireEvent.keyDown(target, press);
      fireEvent.keyDown(target, { ...press, repeat: true });
      fireEvent.keyUp(target, press);
      expect(await screen.findByText(percent(fit / ZOOM_STEP ** 2))).toBeDefined();
    });

    it("should leave the zoom keys to the page with no drawing", async () => {
      await fitViewport();
      const { picker } = await openCreateModal();
      await screen.findByText(SYMBOL_FILE_DROP_PROMPT);
      // Returns false when a command took the key, since it then prevents its default.
      const press = (
        key: string,
        code: string,
        init: KeyboardEventInit = {},
      ): boolean => {
        const free = fireEvent.keyDown(document.body, { key, code, ...init });
        fireEvent.keyUp(document.body, { key, code, ...init });
        return free;
      };
      expect(press("=", "Equal", { ctrlKey: true })).toBe(true);
      expect(press("-", "Minus", { ctrlKey: true })).toBe(true);
      expect(press("!", "Digit1", { shiftKey: true })).toBe(true);
      await loadSVG(picker);
      const fit = await fitZoom();
      expect(press("-", "Minus", { ctrlKey: true })).toBe(false);
      expect(await screen.findByText(percent(fit / ZOOM_STEP))).toBeDefined();
    });

    it("pans the preview while shift-dragging", async () => {
      await fitViewport();
      const { picker, handle } = await openCreateModal();
      await loadSVG(picker);
      await fitZoom(handle.baseElement);
      const wrapper = getPreviewTransformWrapper(handle.baseElement);
      const container = wrapper.parentElement;
      if (container == null) throw new Error("preview container not found");
      fireEvent.mouseDown(container, {
        button: 0,
        shiftKey: true,
        clientX: 100,
        clientY: 100,
      });
      fireEvent.mouseMove(container, { clientX: 120, clientY: 130 });
      await waitFor(() =>
        expect(wrapper.style.transform).toContain("translate(20px, 30px)"),
      );
      fireEvent.mouseUp(container);
      fireEvent.mouseMove(container, { clientX: 200, clientY: 200 });
      expect(wrapper.style.transform).toContain("translate(20px, 30px)");
    });

    it("zooms the preview with the scroll wheel", async () => {
      await fitViewport();
      const { picker, handle } = await openCreateModal();
      await loadSVG(picker);
      const fit = await fitZoom(handle.baseElement);
      const wrapper = getPreviewTransformWrapper(handle.baseElement);
      const container = wrapper.parentElement;
      if (container == null) throw new Error("preview container not found");
      fireEvent.wheel(container, { deltaY: 1 });
      expect(await screen.findByText(percent(fit * 0.9))).toBeDefined();
      fireEvent.wheel(container, { deltaY: -1 });
      expect(await screen.findByText(percent(fit * 0.9 * 1.1))).toBeDefined();
    });

    it("does not zoom the preview with a horizontal scroll", async () => {
      await fitViewport();
      const { picker, handle } = await openCreateModal();
      await loadSVG(picker);
      const fit = await fitZoom(handle.baseElement);
      const wrapper = getPreviewTransformWrapper(handle.baseElement);
      const container = wrapper.parentElement;
      if (container == null) throw new Error("preview container not found");
      fireEvent.wheel(container, { deltaX: 40, deltaY: 0 });
      fireEvent.wheel(container, { deltaX: 40, deltaY: 1 });
      fireEvent.wheel(container, { deltaY: 1 });
      expect(await screen.findByText(percent(fit * 0.9))).toBeDefined();
    });

    it("selects a handle from the preview overlay and re-orients it", async () => {
      const { picker, handle } = await openCreateModal();
      await loadSVG(picker);
      addItem("handle");
      await expectHeading("Handle 1");
      addItem("handle");
      await expectHeading("Handle 2");
      const overlayHandles = getOverlayHandles(handle.baseElement, "left");
      expect(overlayHandles).toHaveLength(2);
      expect(overlayHandles[1].className).toContain("console--selected");
      fireEvent.mouseDown(overlayHandles[0]);
      await waitFor(() =>
        expect(overlayHandles[0].className).toContain("console--selected"),
      );
      await expectHeading("Handle 1");
      fireEvent.click(within(getInspector()).getByRole("button", { name: "Right" }));
      await waitFor(() =>
        expect(getOverlayHandles(handle.baseElement, "right")).toHaveLength(1),
      );
    });

    it("closes at once with no drawing", async () => {
      await openCreateModal();
      await screen.findByText(SYMBOL_FILE_DROP_PROMPT);
      fireEvent.click(screen.getByRole("button", { name: "Close" }));
      await waitFor(() =>
        expect(screen.queryByText(SYMBOL_FILE_DROP_PROMPT)).toBeNull(),
      );
      expect(screen.queryByText("Discard unsaved edits?")).toBeNull();
    });

    it("asks before it drops a loaded drawing on close", async () => {
      const { picker } = await openCreateModal();
      await loadSVG(picker);
      fireEvent.click(screen.getByRole("button", { name: "Close" }));
      expect(await screen.findByText("Discard unsaved edits?")).toBeDefined();
    });

    it("should import nothing while the discard prompt keeps the editor open", async () => {
      const { picker } = await openCreateModal();
      await loadSVG(picker);
      fireEvent.click(screen.getByRole("button", { name: "Import symbol" }));
      expect(await screen.findByText("Discard unsaved edits?")).toBeDefined();
      fireEvent.click(findButton("Keep editing"));
      await waitFor(() =>
        expect(screen.queryByText("Discard unsaved edits?")).toBeNull(),
      );
      expect(screen.getByText("Parts")).toBeDefined();
      // The import picks JSON files, and the loaded drawing came from an SVG pick.
      expect(picker.lastInput().accept).not.toBe(".json");
    });

    it("should start the import once the discard prompt drops the edits", async () => {
      const { picker } = await openCreateModal();
      await loadSVG(picker);
      fireEvent.click(screen.getByRole("button", { name: "Import symbol" }));
      fireEvent.click(await waitFor(() => findButton("Discard")));
      await waitFor(() => expect(picker.lastInput().accept).toBe(".json"));
      expect(screen.queryByText("Parts")).toBeNull();
    });

    it("rejects a non-SVG file without opening the editor", async () => {
      const { picker } = await openCreateModal();
      await pickFile(picker, "not_an_svg.txt", "hello");
      await waitFor(() => expect(screen.queryByText("Parts")).toBeNull());
      expect(screen.getByText(SYMBOL_FILE_DROP_PROMPT)).toBeDefined();
    });
  });

  describe("edit mode", () => {
    // The client that saves keeps its edits in its cache even when the Core refuses
    // them, so a new client reads what the Core stored.
    const retrieveStored = async (
      key: schematic.symbol.Key,
    ): Promise<schematic.symbol.Symbol> =>
      await createTestClient().schematics.symbols.retrieve(key);

    // openEditor opens the editor and returns before the symbol loads.
    const openEditor = async (
      symbolKey: schematic.symbol.Key,
      grp: group.Key,
      extra?: ReactElement,
      os?: runtime.OS,
    ) => {
      const handle = await renderModalOpener(
        Schematic.Symbol.Edit.useModal,
        [{ symbolKey, group: grp }],
        {
          client,
          additionalRegistry: theming.REGISTRY,
          extra,
          bindings: BINDINGS,
          os,
        },
      );
      return handle;
    };

    // renderEditor opens the editor and waits for the uses of the symbol, which load
    // after the form. Save ignores a click until they load.
    const renderEditor = async (
      symbolKey: schematic.symbol.Key,
      grp: group.Key,
      extra?: ReactElement,
      os?: runtime.OS,
    ) => {
      const handle = await openEditor(symbolKey, grp, extra, os);
      await screen.findByText(
        /^(No schematic uses this symbol yet|Used on \d+ schematics?)$/,
      );
      return handle;
    };

    // openEditModal opens the editor on a new symbol with no state, as a client or the
    // v5 migration creates one, and adds Part 1.
    const openEditModal = async (markup?: string) => {
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("stateless"));
      if (markup != null) payload.data.drawing = { type: "svg", markup };
      const symbol = await client.schematics.symbols.create({
        ...payload,
        group: grp.key,
      });
      expect(symbol.data.states).toEqual([]);
      const handle = await renderEditor(symbol.key, grp.key);
      await waitFor(() => expect(findNameInput().value).toBe(symbol.name));
      addItem("part");
      await keepNewName();
      await expectPart("Part 1");
      return { symbol, handle };
    };

    // getInspectorBody returns the part of the inspector that scrolls.
    const getInspectorBody = () => {
      const box = getInspectorSection("Look").closest<HTMLElement>(
        ".console-symbol-inspector__body",
      );
      assertDefined(box, "the section is in no inspector body");
      return box;
    };

    // scrollToEnd scrolls box down, and fails when its content fits.
    const scrollToEnd = (box: HTMLElement) => {
      box.scrollTop = box.scrollHeight;
      expect(box.scrollTop).toBeGreaterThan(0);
    };

    it("should scroll the fields of the inspector under a header that holds still", async () => {
      await openEditModal();
      const line = getInspectorSection("Look");
      const box = getInspectorBody();
      const name = within(getInspector()).getByDisplayValue("Part 1");
      const { top } = name.getBoundingClientRect();
      const { fits, scrolls } = scrollGaps(line, box);
      expect(scrolls).toEqual(fits);
      expect(fits.right).toBe(fits.left);
      scrollToEnd(box);
      expect(name.getBoundingClientRect().top).toBe(top);
    });

    it("should show the fields from the top when another part is selected", async () => {
      await openEditModal();
      addItem("part");
      await keepNewName();
      await expectPart("Part 2");
      // Too short for the fields of either part.
      getInspector().style.height = "200px";
      scrollToEnd(getInspectorBody());
      await selectTreeItem("Part 1");
      await expectPart("Part 1");
      expect(getInspectorBody().scrollTop).toBe(0);
      // The fields of this part scroll too, so 0 is not for lack of room.
      scrollToEnd(getInspectorBody());
    });

    const retrieveStoredCommands = async (key: schematic.Key) =>
      (await createTestClient().schematics.retrieve(key)).nodes.map(({ config }) =>
        config.variant === "symbol" ? config.commands : undefined,
      );

    // openUsedSymbol opens the editor on a symbol that two schematics use. The nodes of
    // used bind the Vent command, and the node of unbound binds nothing. Each of others
    // names one more schematic whose node binds nothing.
    const openUsedSymbol = async (others: string[] = []) => {
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("vessel"));
      payload.data.commands = [
        { key: "vent", name: "Vent", value: { type: "fixed", value: 1 } },
      ];
      const symbol = await client.schematics.symbols.create({
        ...payload,
        group: grp.key,
      });
      const ch = await client.channels.create({
        name: uniqueName("vent_cmd"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const project = await client.projects.create({ name: uniqueName("project") });
      const createNode = (key: string, name: string, bound: boolean) => ({
        key,
        name,
        position: { x: 0, y: 0 },
        zIndex: 0,
        config: schematic.nodeConfigZ.parse({
          variant: "symbol",
          spec: { type: "custom", key: symbol.key },
          commands: bound ? [{ key: "vent", channel: ch.key }] : [],
        }),
      });
      const used = await client.schematics.create({
        project: project.key,
        name: uniqueName("plant"),
        nodes: [
          createNode("vessel", "Vessel 1", true),
          createNode("unnamed", "", true),
        ],
      });
      const unbound = await client.schematics.create({
        project: project.key,
        name: uniqueName("spare"),
        nodes: [createNode("spare", "Spare vessel", false)],
      });
      for (const name of others)
        await client.schematics.create({
          project: project.key,
          name,
          nodes: [createNode("spare", "Spare vessel", false)],
        });
      await renderEditor(symbol.key, grp.key);
      await waitFor(() => expect(findNameInput().value).toBe(symbol.name));
      return { symbol, used, unbound };
    };

    const removeVent = (): void => {
      showTab("Data");
      fireEvent.click(screen.getByRole("button", { name: "Remove Vent" }));
    };

    it("fits and saves the preview of a symbol with no preview viewport", async () => {
      await fitViewport();
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("unzoomed"));
      const { previewViewport: _, ...data } = payload.data;
      const symbol = await client.schematics.symbols.create({
        ...payload,
        data,
        group: grp.key,
      });
      expect(symbol.data.previewViewport).toBeUndefined();
      await renderEditor(symbol.key, grp.key);
      const fit = await fitZoom();
      pressKey("-", "Minus", { ctrlKey: true });
      expect(await screen.findByText(percent(fit / ZOOM_STEP))).toBeDefined();
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const { previewViewport } = (await retrieveStored(symbol.key)).data;
        expect(previewViewport?.zoom).toBeCloseTo(fit / ZOOM_STEP);
        expect(previewViewport?.position).toEqual({ x: 0, y: 0 });
      });
    });

    it("saves a new part and its stroke on a symbol with no state", async () => {
      const { symbol } = await openEditModal();
      fireEvent.click(
        (await openPaint("Stroke")).getByRole("menuitem", { name: "Color" }),
      );
      fireEvent.change(await screen.findByLabelText("Hex"), {
        target: { value: "ff0000" },
      });
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await retrieveStored(symbol.key);
        expect(saved.data.states).toEqual([]);
        const part = saved.data.parts.find((p) => p.name === "Part 1");
        assertDefined(part);
        expect(saved.data.looks.find((l) => l.part === part.key)?.stroke).toEqual({
          type: "color",
          value: { type: "fixed", value: color.construct("#ff0000") },
        });
      });
    });

    it("offers a global symbol no color of a project", async () => {
      const project = await client.projects.create({ name: uniqueName("project") });
      const [shared, owned] = await client.colors.create([
        { name: uniqueName("color"), light: "#00FF00" },
        { name: uniqueName("color"), light: "#0000FF", project: project.key },
      ]);
      await openEditModal();
      const paint = await openPaint("Stroke");
      fireEvent.click(paint.getByRole("menuitem", { name: "Color" }));
      fireEvent.click(await paint.findByText("Library"));
      expect(await screen.findByRole("button", { name: shared.name })).toBeDefined();
      expect(screen.queryByRole("button", { name: owned.name })).toBeNull();
    });

    it("bands a stroke in the theme of the preview", async () => {
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("banded"));
      const symbol = await client.schematics.symbols.create({
        ...payload,
        group: grp.key,
        data: {
          ...payload.data,
          drawing: {
            type: "svg",
            markup:
              '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
              '<rect class="main" width="10" height="10"/></svg>',
          },
          parts: [{ key: "main", name: "Main", selectors: [".main"] }],
          looks: [
            {
              key: "stroke",
              part: "main",
              stroke: {
                type: "color",
                value: { type: "fixed", value: color.construct("#ffffff") },
              },
            },
          ],
        },
      });
      const handle = await renderEditor(symbol.key, grp.key);
      const stroke = () => getPreviewShape<SVGElement>("rect.main").style.stroke;
      // The light theme shows white as black.
      await waitFor(() => expect(stroke()).toBe("rgb(0, 0, 0)"));
      fireEvent.click(getIconButton(handle.baseElement, "light-mode"));
      await waitFor(() => expect(stroke()).toBe("rgb(255, 255, 255)"));
    });

    it("asks before a save removes bindings from a schematic that uses the symbol", async () => {
      const { used, unbound } = await openUsedSymbol();
      removeVent();
      fireEvent.click(findButton("Save"));
      await screen.findByText(used.name);
      await screen.findByText("Vessel 1 loses the Vent binding.");
      await screen.findByText("Custom symbol loses the Vent binding.");
      await screen.findByText(unbound.name);
      await screen.findByText("Each node keeps its bindings.");
      fireEvent.click(findLastButton("Save"));
      await waitFor(async () =>
        expect(await retrieveStoredCommands(used.key)).toEqual([[], []]),
      );
    });

    it("lists the schematics that use the symbol with the numbers in names by value", async () => {
      const base = uniqueName("rig");
      await openUsedSymbol(["10", "2", "1"].map((n) => `${base}-${n}`));
      removeVent();
      fireEvent.click(findButton("Save"));
      await screen.findByText(`${base}-10`);
      const listed = screen.getAllByText((text) => text.startsWith(base));
      expect(listed.map((el) => el.textContent)).toEqual([
        `${base}-1`,
        `${base}-2`,
        `${base}-10`,
      ]);
      fireEvent.click(findLastButton("Cancel"));
    });

    it("keeps the symbol and its bindings when the save confirm is canceled", async () => {
      const { symbol, used } = await openUsedSymbol();
      removeVent();
      fireEvent.click(findButton("Save"));
      await screen.findByText("Vessel 1 loses the Vent binding.");
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() =>
        expect(screen.queryByText("Vessel 1 loses the Vent binding.")).toBeNull(),
      );
      expect(findNameInput().value).toBe(symbol.name);
      expect((await retrieveStored(symbol.key)).data.commands).toHaveLength(1);
      const commands = await retrieveStoredCommands(used.key);
      expect(commands.map((c) => c?.length)).toEqual([1, 1]);
    });

    it("saves a zoom and a rename of a symbol in use without asking", async () => {
      await fitViewport();
      const { symbol } = await openUsedSymbol();
      const fit = await fitZoom();
      pressKey("-", "Minus", { ctrlKey: true });
      await screen.findByText(percent(fit / ZOOM_STEP));
      const renamed = uniqueName("renamed_vessel");
      fireEvent.change(findNameInput(), { target: { value: renamed } });
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).name).toBe(renamed),
      );
      const stored = await retrieveStored(symbol.key);
      expect(stored.data.previewViewport?.zoom).toBeCloseTo(fit / ZOOM_STEP);
    });

    it("loads the existing symbol and renames it on save", async () => {
      const grp = await createParentGroup();
      const original = uniqueName("existing");
      const symbol = await client.schematics.symbols.create({
        ...createSymbolPayload(original),
        group: grp.key,
      });
      await renderEditor(symbol.key, grp.key);
      const nameInput = await waitFor(() => {
        const input = findNameInput();
        expect(input.value).toBe(original);
        return input;
      });
      const renamed = uniqueName("renamed_symbol");
      fireEvent.change(nameInput, { target: { value: renamed } });
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const retrieved = await client.schematics.symbols.retrieve(symbol.key);
        expect(retrieved.name).toBe(renamed);
      });
    });

    // openStored opens the editor on a new symbol, and edits nothing.
    const openStored = async () => {
      const grp = await createParentGroup();
      const symbol = await client.schematics.symbols.create({
        ...createSymbolPayload(uniqueName("stored")),
        group: grp.key,
      });
      await renderEditor(symbol.key, grp.key);
      await waitFor(() => expect(findNameInput().value).toBe(symbol.name));
      return symbol;
    };

    const closeEditor = (): void => {
      fireEvent.click(screen.getByRole("button", { name: "Close" }));
    };

    const expectClosed = async (): Promise<void> => {
      await waitFor(() => expect(screen.queryByLabelText("Symbol name")).toBeNull());
      expect(screen.queryByText("Discard unsaved edits?")).toBeNull();
    };

    it.each([
      { name: "when nothing changed", close: closeEditor },
      {
        name: "on Cancel with no edits",
        close: () => fireEvent.click(findButton("Cancel")),
      },
      {
        name: "when an edit is undone",
        close: ({ name }: schematic.symbol.Symbol) => {
          fireEvent.change(findNameInput(), {
            target: { value: uniqueName("renamed") },
          });
          fireEvent.change(findNameInput(), { target: { value: name } });
          closeEditor();
        },
      },
    ])("closes at once $name", async ({ close }) => {
      close(await openStored());
      await expectClosed();
    });

    it("asks before Cancel drops edits made while the uses load", async () => {
      const grp = await createParentGroup();
      const symbol = await client.schematics.symbols.create({
        ...createSymbolPayload(uniqueName("loading")),
        group: grp.key,
      });
      holdRequests(
        client,
        (target, req) =>
          target === "/schematic/symbol/retrieve" &&
          typeof req === "object" &&
          req != null &&
          "includeUses" in req &&
          req.includeUses === true,
      );
      await openEditor(symbol.key, grp.key);
      await waitFor(() => expect(findNameInput().value).toBe(symbol.name));
      fireEvent.change(findNameInput(), { target: { value: uniqueName("renamed") } });
      fireEvent.click(findButton("Cancel"));
      expect(await screen.findByText("Discard unsaved edits?")).toBeDefined();
      expect(screen.queryByText("No schematic uses this symbol yet")).toBeNull();
    });

    it("asks before Cancel drops unsaved edits", async () => {
      await openStored();
      fireEvent.change(findNameInput(), { target: { value: uniqueName("renamed") } });
      fireEvent.click(findButton("Cancel"));
      expect(await screen.findByText("Discard unsaved edits?")).toBeDefined();
      expect(findNameInput()).toBeDefined();
    });

    it("closes at once on Escape after a zoom of the preview", async () => {
      await fitViewport();
      await openStored();
      const fit = await fitZoom();
      pressKey("-", "Minus", { ctrlKey: true });
      // A modal takes an Escape only from an element inside it.
      const zoom = await screen.findByText(percent(fit / ZOOM_STEP));
      fireEvent.keyDown(zoom, { code: "Escape", key: "Escape" });
      fireEvent.keyUp(zoom, { code: "Escape", key: "Escape" });
      await expectClosed();
    });

    it("asks before it drops unsaved edits on close", async () => {
      const symbol = await openStored();
      const renamed = uniqueName("renamed");
      fireEvent.change(findNameInput(), { target: { value: renamed } });
      closeEditor();
      expect(await screen.findByText("Discard unsaved edits?")).toBeDefined();
      fireEvent.click(findButton("Keep editing"));
      await waitFor(() =>
        expect(screen.queryByText("Discard unsaved edits?")).toBeNull(),
      );
      expect(findNameInput().value).toBe(renamed);
      closeEditor();
      fireEvent.click(await waitFor(() => findButton("Discard")));
      await waitFor(() => expect(screen.queryByLabelText("Symbol name")).toBeNull());
      expect((await retrieveStored(symbol.key)).name).toBe(symbol.name);
    });

    const BODY: schematic.symbol.Part = {
      key: "body",
      name: "Body",
      selectors: ["#a"],
    };
    const GREEN = color.construct("#2fb36b");

    const createState = (enumeration?: string): schematic.symbol.State => ({
      type: "enumeration",
      key: "active",
      name: "Active",
      enumeration,
      match: { type: "exact" },
      default: 0,
    });

    // createEnumeration creates an enumeration whose one entry, Closed at 0, is green.
    const createEnumeration = async () =>
      await client.enumerations.create({
        name: uniqueName("valve"),
        entries: [
          {
            key: "closed",
            value: 0,
            name: "Closed",
            color: { type: "fixed", value: GREEN },
          },
        ],
      });

    // openPainted opens the editor on a new symbol whose one part, Body, selects #a,
    // and selects Body.
    const openPainted = async (
      data: Partial<schematic.symbol.Spec>,
      extra?: ReactElement,
      os?: runtime.OS,
    ) => {
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("painted"));
      const symbol = await client.schematics.symbols.create({
        ...payload,
        group: grp.key,
        data: { ...payload.data, parts: [BODY], ...data },
      });
      await renderEditor(symbol.key, grp.key, extra, os);
      await selectTreeItem("Body");
      await expectPart("Body");
      return symbol;
    };

    // openDrawing opens the editor on a new symbol that draws markup and has no parts.
    const openDrawing = async (markup: string) => {
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("drawn"));
      const symbol = await client.schematics.symbols.create({
        ...payload,
        group: grp.key,
        data: { ...payload.data, drawing: { type: "svg", markup } },
      });
      await renderEditor(symbol.key, grp.key);
      await waitFor(() => expect(findNameInput().value).toBe(symbol.name));
      return symbol;
    };

    const drawnStroke = (): string => {
      const { stroke } = getComputedStyle(getPreviewShape("#body"));
      return color.hex(color.construct(stroke));
    };

    it("keeps Drawing from a part that the whole drawing paints", async () => {
      await openPainted({ looks: [{ key: "node", fill: { type: "node" } }] });
      const paints = await openPaint("Fill");
      await waitFor(() =>
        expect(disabled(paints.getByRole("menuitem", { name: "Drawing" }))).toBe(true),
      );
    });

    it("gives an overriding part the paint of the whole drawing back", async () => {
      const node: schematic.symbol.Look = { key: "node", fill: { type: "node" } };
      const symbol = await openPainted({
        states: [createState()],
        looks: [
          node,
          {
            key: "red",
            part: "body",
            when: { type: "equals", state: "active", values: [0] },
            fill: {
              type: "color",
              value: { type: "fixed", value: color.construct("#ff0000") },
            },
          },
        ],
      });
      await pickValue("Base");
      fireEvent.click(
        (await openPaint("Fill")).getByRole("menuitem", { name: "Drawing" }),
      );
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([node]),
      );
    });

    it("draws a node color paint in a sample color in the preview", async () => {
      await openPainted({
        parts: [{ ...BODY, selectors: ["#body"] }],
        looks: [{ key: "node", part: "body", fill: { type: "node" } }],
      });
      const { primary } = Theming.themeZ.parse(Theming.SYNNAX_DARK).colors;
      await waitFor(() =>
        expect(getPreviewShape("#body").getAttribute("fill")).toBe(
          color.hex(primary.z),
        ),
      );
    });

    it("saves the state color at a value with no entry, in the default entry", async () => {
      const enumeration = await createEnumeration();
      // A look on 1 lists that value, which has no entry, in the strip.
      const shown: schematic.symbol.Look = {
        key: "shown",
        part: "body",
        when: { type: "equals", state: "active", values: [1] },
        hidden: false,
      };
      const symbol = await openPainted({
        states: [createState(enumeration.key)],
        looks: [shown],
      });
      await pickValue("1");
      fireEvent.click(
        (await openPaint("Fill")).getByRole("menuitem", { name: "State color" }),
      );
      await waitFor(() => expect(getPaintHex("Fill")).toBe(color.hex(GREEN)));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([
          { ...shown, fill: { type: "entry", state: "active" } },
        ]),
      );
    });

    it("shows an entry paint in the color of its own state", async () => {
      const active = await createEnumeration();
      const red = color.construct("#d64545");
      const faults = await client.enumerations.create({
        name: uniqueName("fault"),
        entries: [
          { key: "ok", value: 0, name: "OK", color: { type: "fixed", value: red } },
        ],
      });
      await openPainted({
        states: [
          createState(active.key),
          { ...createState(faults.key), key: "fault", name: "Fault" },
        ],
        looks: [
          { key: "fill", part: "body", fill: { type: "entry", state: "active" } },
        ],
      });
      await pickState("Fault");
      await pickValue("OK");
      await waitFor(() => expect(getPaintHex("Fill")).toBe(color.hex(GREEN)));
    });

    const RED = color.construct("#ff0000");

    // PAINTED gives Body the entry color of Active, and a red stroke at Active 0.
    const PAINTED: schematic.symbol.Look[] = [
      { key: "fill", part: "body", fill: { type: "entry", state: "active" } },
      {
        key: "base",
        part: "body",
        when: { type: "equals", state: "active", values: [0] },
        stroke: { type: "color", value: { type: "fixed", value: RED } },
      },
    ];

    // editTrip opens a symbol with looks, then edits Fault at Trip (2). Active also has
    // an entry at 2, which a preview that gave 2 to every state would draw.
    const editTrip = async (
      faultEntries: { key: string; value: number; name: string }[] = [
        { key: "ok", value: 0, name: "OK" },
        { key: "trip", value: 2, name: "Trip" },
      ],
      looks: schematic.symbol.Look[] = PAINTED,
    ) => {
      const active = await client.enumerations.create({
        name: uniqueName("valve"),
        entries: [
          {
            key: "closed",
            value: 0,
            name: "Closed",
            color: { type: "fixed", value: GREEN },
          },
          {
            key: "jammed",
            value: 2,
            name: "Jammed",
            color: { type: "fixed", value: color.construct("#3366ff") },
          },
        ],
      });
      const faults = await client.enumerations.create({
        name: uniqueName("fault"),
        entries: faultEntries,
      });
      await openPainted({
        parts: [{ ...BODY, selectors: ["#body"] }],
        states: [
          createState(active.key),
          {
            type: "enumeration",
            key: "fault",
            name: "Fault",
            enumeration: faults.key,
            match: { type: "exact" },
            default: 2,
          },
        ],
        looks,
      });
      await pickState("Fault");
      await pickValue("Trip");
    };

    it("draws every other state at its default while it edits a value", async () => {
      await editTrip();
      await waitFor(() => {
        const shape = getPreviewShape("#body");
        expect(getComputedStyle(shape).fill).toBe("rgb(47, 179, 107)");
        expect(getComputedStyle(shape).stroke).toBe("rgb(255, 0, 0)");
      });
      expect(getPaintHex("Fill")).toBe(color.hex(GREEN));
    });

    it("locks Drawing at a value under a look of another state", async () => {
      await editTrip();
      await waitFor(() => expect(getPaintHex("Stroke")).toBe(color.hex(RED)));
      const drawing = (await openPaint("Stroke")).getByRole("menuitem", {
        name: "Drawing",
      });
      expect(disabled(drawing)).toBe(true);
      fireEvent.pointerEnter(drawing);
      expect((await screen.findByRole("tooltip")).textContent).toBe(
        "Active sets this paint.",
      );
    });

    const hiddenAtActive = (part?: string): schematic.symbol.Look[] => [
      {
        key: "hide",
        part,
        when: { type: "equals", state: "active", values: [0] },
        hidden: true,
      },
    ];

    const bodyDisplay = (): string =>
      getComputedStyle(getPreviewShape("#body")).display;

    it("shows a part at a value over a look of another state that hides it", async () => {
      await editTrip([{ key: "trip", value: 2, name: "Trip" }], hiddenAtActive("body"));
      await waitFor(() => expect(bodyDisplay()).toBe("none"));
      fireEvent.click(getCheckbox("Visible"));
      await waitFor(() => expect(bodyDisplay()).not.toBe("none"));
    });

    it("shows the drawing at a value over a look of another state that hides it", async () => {
      await editTrip([{ key: "trip", value: 2, name: "Trip" }], hiddenAtActive());
      await selectTreeItem("Whole drawing");
      await expectWhole();
      await waitFor(() => expect(bodyDisplay()).toBe("none"));
      fireEvent.click(getCheckbox("Visible"));
      await waitFor(() => expect(bodyDisplay()).not.toBe("none"));
    });

    it("locks Blink at a value under a blink of another state", async () => {
      await editTrip(
        [{ key: "trip", value: 2, name: "Trip" }],
        [
          {
            key: "blink",
            part: "body",
            when: { type: "equals", state: "active", values: [0] },
            blink: { period: 1e9 },
          },
        ],
      );
      await waitFor(() => expect(getCheckbox("Blink").checked).toBe(true));
      expect(getCheckbox("Blink").disabled).toBe(true);
    });

    it("edits a value over a look of another state", async () => {
      await editTrip([{ key: "trip", value: 2, name: "Trip" }]);
      await waitFor(() => expect(getPaintHex("Stroke")).toBe(color.hex(RED)));
      fireEvent.click(
        (await openPaint("Stroke")).getByRole("menuitem", { name: "Node color" }),
      );
      const { primary } = Theming.themeZ.parse(Theming.SYNNAX_DARK).colors;
      await waitFor(() => expect(drawnStroke()).toBe(color.hex(primary.z)));
    });

    it("draws the first state of a symbol with no Active state at its default", async () => {
      const faults = await client.enumerations.create({
        name: uniqueName("fault"),
        entries: [
          { key: "ok", value: 0, name: "OK", color: { type: "fixed", value: RED } },
          {
            key: "trip",
            value: 2,
            name: "Trip",
            color: { type: "fixed", value: GREEN },
          },
        ],
      });
      await openPainted({
        parts: [{ ...BODY, selectors: ["#body"] }],
        states: [
          {
            type: "enumeration",
            key: "fault",
            name: "Fault",
            enumeration: faults.key,
            match: { type: "exact" },
            default: 2,
          },
        ],
        looks: [{ key: "fill", part: "body", fill: { type: "entry", state: "fault" } }],
      });
      expect(await getStripValue("Trip")).toBeDefined();
      expect(pressed(await getStripValue("All states"))).toBe(true);
      await waitFor(() =>
        expect(getComputedStyle(getPreviewShape("#body")).fill).toBe(
          "rgb(47, 179, 107)",
        ),
      );
    });

    it("draws a valve in its color at All states and at Closed", async () => {
      // The Core's built-in valve enumeration, whose Closed entry has no color.
      const valve = "0fdb5bf9-8929-4839-84f4-5bc0cda63344";
      await openPainted({
        parts: [{ ...BODY, selectors: ["#body"] }],
        states: [createState(valve)],
        looks: [
          { key: "stroke", part: "body", stroke: { type: "entry", state: "active" } },
        ],
      });
      // The preview takes the app theme, which is light here.
      const { primary } = Theming.themeZ.parse(Theming.SYNNAX_LIGHT).colors;
      expect(pressed(await getStripValue("All states"))).toBe(true);
      await waitFor(() => expect(drawnStroke()).toBe(color.hex(primary.z)));
      await pickValue("Closed");
      expect(pressed(await getStripValue("Closed"))).toBe(true);
      // A shut valve keeps its color.
      await waitFor(() => expect(drawnStroke()).toBe(color.hex(primary.z)));
    });

    it("saves a contrast paint on the state", async () => {
      const enumeration = await createEnumeration();
      const symbol = await openPainted({
        states: [createState(enumeration.key)],
      });
      fireEvent.click(
        (await openPaint("Fill")).getByRole("menuitem", { name: "Contrast" }),
      );
      await waitFor(() =>
        expect(queryIcon(getPaint("Fill"), "contrast")).not.toBeNull(),
      );
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([
          {
            key: expect.any(String),
            part: "body",
            fill: { type: "contrast", state: "active" },
          },
        ]),
      );
    });

    it("shows the paint that the whole drawing gives a part with none", async () => {
      await openPainted({ looks: [{ key: "node", fill: { type: "node" } }] });
      expect(queryIcon(getPaint("Fill"), "node")).not.toBeNull();
    });

    it("shows a part that the whole drawing hides", async () => {
      const symbol = await openPainted({ looks: [{ key: "hide", hidden: true }] });
      expect(getCheckbox("Visible").checked).toBe(false);
      fireEvent.click(getCheckbox("Visible"));
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(true));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([
          { key: "hide", hidden: true },
          { key: expect.any(String), part: "body", hidden: false },
        ]),
      );
    });

    it("keeps the blink and motion that the whole drawing gives a part", async () => {
      await openPainted({
        looks: [
          { key: "all", blink: { period: 1e9 }, motion: { type: "spin", rate: 1 } },
        ],
      });
      expect(getCheckbox("Blink").checked).toBe(true);
      expect(getCheckbox("Blink").disabled).toBe(true);
      for (const kind of ["None", "Spin", "Flow"])
        expect(disabled(getChoice("Motion", kind))).toBe(true);
      expect(screen.getByLabelText<HTMLInputElement>("Motion rate").disabled).toBe(
        true,
      );
    });

    it("clears the own blink and motion of a part under those of the drawing", async () => {
      const all: schematic.symbol.Look = {
        key: "all",
        blink: { period: 1e9 },
        motion: { type: "spin", rate: 1 },
      };
      const symbol = await openPainted({
        looks: [
          all,
          {
            key: "own",
            part: "body",
            blink: { period: 1e9 },
            motion: { type: "flow", rate: 1 },
          },
        ],
      });
      expect(getCheckbox("Blink").disabled).toBe(false);
      fireEvent.click(getCheckbox("Blink"));
      await waitFor(() => expect(getCheckbox("Blink").disabled).toBe(true));
      fireEvent.click(getChoice("Motion", "None"));
      await waitFor(() => expect(disabled(getChoice("Motion", "None"))).toBe(true));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([all]),
      );
    });

    const atActive: schematic.symbol.Condition = {
      type: "equals",
      state: "active",
      values: [1],
    };
    const atBase: schematic.symbol.Condition = {
      type: "equals",
      state: "active",
      values: [0],
    };

    it("keeps a part shown at every value where the drawing hides it", async () => {
      const hide: schematic.symbol.Look = { key: "hide", when: atActive, hidden: true };
      const symbol = await openPainted({
        states: [createState()],
        looks: [hide],
      });
      fireEvent.click(getCheckbox("Visible"));
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(false));
      fireEvent.click(getCheckbox("Visible"));
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(true));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([
          hide,
          { key: expect.any(String), part: "body", hidden: false },
        ]),
      );
    });

    it("shows and hides a part at each value of a state", async () => {
      const hide: schematic.symbol.Look = { key: "hide", when: atActive, hidden: true };
      const symbol = await openPainted({
        states: [createState()],
        looks: [hide],
      });
      await pickValue("Active");
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(false));
      fireEvent.click(getCheckbox("Visible"));
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(true));
      await pickValue("Base");
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(true));
      fireEvent.click(getCheckbox("Visible"));
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(false));
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const { looks } = (await retrieveStored(symbol.key)).data;
        expect(looks).toHaveLength(3);
        expect(looks).toEqual(
          expect.arrayContaining([
            hide,
            { key: expect.any(String), part: "body", when: atActive, hidden: false },
            { key: expect.any(String), part: "body", when: atBase, hidden: true },
          ]),
        );
      });
    });

    it("hides a part at a value of the state that the strip shows", async () => {
      const fault = { ...createState(), key: "fault", name: "Fault" };
      const symbol = await openPainted({
        states: [createState(), fault],
      });
      await pickState("Fault");
      await pickValue("Active");
      fireEvent.click(getCheckbox("Visible"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([
          {
            key: expect.any(String),
            part: "body",
            when: { type: "equals", state: "fault", values: [1] },
            hidden: true,
          },
        ]),
      );
    });

    it("edits the first enumeration state of a symbol with no active state", async () => {
      const fault = { ...createState(), key: "fault", name: "Fault" };
      const symbol = await openPainted({ states: [fault] });
      await pickValue("Active");
      fireEvent.click(getCheckbox("Visible"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const { looks, states } = (await retrieveStored(symbol.key)).data;
        expect(looks).toEqual([
          {
            key: expect.any(String),
            part: "body",
            when: { type: "equals", state: "fault", values: [1] },
            hidden: true,
          },
        ]);
        expect(states).toEqual([fault]);
      });
    });

    it("edits every value of a state that the strip picks", async () => {
      const enumeration = await client.enumerations.create({
        name: uniqueName("fault"),
        entries: [
          { key: "ok", value: 0, name: "OK" },
          { key: "trip", value: 2, name: "Trip" },
        ],
      });
      await openPainted({
        states: [
          createState(),
          {
            type: "enumeration",
            key: "fault",
            name: "Fault",
            enumeration: enumeration.key,
            match: { type: "exact" },
            default: 2,
          },
        ],
      });
      await pickValue("Active");
      await pickState("Fault");
      expect(await getStripValue("Trip")).toBeDefined();
      expect(pressed(await getStripValue("All states"))).toBe(true);
    });

    it("lists the entries of a picked state and the values of its looks", async () => {
      const enumeration = await client.enumerations.create({
        name: uniqueName("fault"),
        entries: [
          { key: "ok", value: 0, name: "OK" },
          { key: "warn", value: 1, name: "Warn" },
          { key: "trip", value: 2, name: "Trip" },
        ],
      });
      const fault = { ...createState(enumeration.key), key: "fault", name: "Fault" };
      await openPainted({
        states: [createState(), fault],
        looks: [
          {
            key: "odd",
            part: "body",
            when: { type: "equals", state: "fault", values: [5] },
            hidden: true,
          },
        ],
      });
      await pickState("Fault");
      const values = () =>
        within(screen.getByLabelText("Edit state"))
          .getAllByRole("button")
          .map((b) => b.textContent);
      await waitFor(() =>
        expect(values()).toEqual(["All states", "OK", "Warn", "Trip", "5"]),
      );
      await pickValue("5");
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(false));
    });

    it("names the picked value beside the looks it edits", async () => {
      await openPainted({ states: [createState()] });
      const look = () => within(getInspectorSection("Look"));
      expect(look().queryByText("Active")).toBeNull();
      await pickValue("Active");
      expect(await look().findByText("Active")).toBeDefined();
      await pickValue("All states");
      await waitFor(() => expect(look().queryByText("Active")).toBeNull());
    });

    it("adds a state that the strip can pick", async () => {
      await openPainted({ states: [createState()] });
      addItem("state");
      await keepNewName();
      await pickState("State 2");
      expect(
        await within(getStateStrip()).findByRole("button", { name: "State State 2" }),
      ).toBeDefined();
    });

    it("lists many states in order in the strip", async () => {
      const stateNames = ["Active", "B", "C", "D", "E", "F", "G", "H"];
      await openPainted({
        states: stateNames.map((name, i) => ({
          ...createState(),
          key: i === 0 ? "active" : name.toLowerCase(),
          name,
        })),
      });
      const states = await openSelect("State", getStateStrip());
      expect(names(states)).toEqual(stateNames);
      fireEvent.click(states.getByRole("option", { name: "H" }));
      expect(
        await within(getStateStrip()).findByRole("button", { name: "State H" }),
      ).toBeDefined();
    });

    // openFaulted opens a symbol with a Fault state, which one look hides Body on, one
    // command sets, and one click on Body sends that command.
    const openFaulted = async () =>
      await openPainted({
        states: [createState(), { ...createState(), key: "fault", name: "Fault" }],
        looks: [
          {
            key: "odd",
            part: "body",
            when: { type: "equals", state: "fault", values: [1] },
            hidden: true,
          },
        ],
        commands: [
          {
            key: "trip",
            name: "Trip",
            state: "fault",
            value: { type: "fixed", value: 1 },
          },
        ],
        interactions: [{ type: "fire", key: "c", part: "body", command: "trip" }],
      });

    const removeItem = (name: string): void => {
      showTab("Data");
      fireEvent.click(screen.getByRole("button", { name: `Remove ${name}` }));
    };

    it("removes a state and its looks after a confirm", async () => {
      const symbol = await openFaulted();
      removeItem("Fault");
      expect(
        await screen.findByText("Its uses go with it: 1 look, 1 command, and 1 click."),
      ).toBeDefined();
      fireEvent.click(findButton("Remove"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await retrieveStored(symbol.key);
        expect(saved.data.states.map((st) => st.key)).toEqual(["active"]);
        expect(saved.data.looks).toEqual([]);
        expect(saved.data.commands).toEqual([]);
        expect(saved.data.interactions).toEqual([]);
      });
    });

    it("removes a state with no uses at once", async () => {
      const fault = { ...createState(), key: "fault", name: "Fault" };
      await openPainted({ states: [createState(), fault] });
      removeItem("Fault");
      await waitFor(() => expect(screen.queryByText("Fault")).toBeNull());
      expect(screen.queryByText(/Its uses go with it/)).toBeNull();
    });

    it("opens the name of a new state for edit, and a rename keeps its key", async () => {
      const symbol = await openPainted({
        states: [createState()],
      });
      addItem("state");
      const name = await awaitTextEditingElement();
      commitTextEdit(name, "Mode");
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const [, state] = (await retrieveStored(symbol.key)).data.states;
        expect(state.name).toBe("Mode");
        expect(name.id).toBe(`symbol-state-${state.key}`);
      });
    });

    it("keeps a state and its looks on a cancel", async () => {
      const symbol = await openFaulted();
      removeItem("Fault");
      await screen.findByText("Its uses go with it: 1 look, 1 command, and 1 click.");
      fireEvent.click(findLastButton("Cancel"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await retrieveStored(symbol.key);
        expect(saved.data.states.map((st) => st.key)).toEqual(["active", "fault"]);
        expect(saved.data.looks).toHaveLength(1);
        expect(saved.data.interactions).toHaveLength(1);
      });
    });

    it("edits every value of the state left when the state of the strip goes", async () => {
      const fault = { ...createState(), key: "fault", name: "Fault" };
      await openPainted({ states: [createState(), fault] });
      await pickValue("Base");
      removeItem("Active");
      await waitFor(async () =>
        expect(pressed(await getStripValue("All states"))).toBe(true),
      );
      expect(
        within(getStateStrip()).queryByRole("button", { name: /^State/ }),
      ).toBeNull();
    });

    it("adds a command that sends 0 and opens its name for edit", async () => {
      const symbol = await openPainted({
        states: [createState()],
      });
      addItem("command");
      expect(
        await within(screen.getByRole("tabpanel")).findByText("Sends 0"),
      ).toBeDefined();
      const name = await awaitTextEditingElement();
      commitTextEdit(name, "Open");
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const { commands } = (await retrieveStored(symbol.key)).data;
        expect(commands).toEqual([
          { key: expect.any(String), name: "Open", value: { type: "fixed", value: 0 } },
        ]);
        expect(name.id).toBe(`symbol-command-${commands[0].key}`);
      });
    });

    it("removes a command and its click after a confirm", async () => {
      const symbol = await openPainted({
        states: [createState()],
        commands: [{ key: "on", name: "On", value: { type: "fixed", value: 1 } }],
        interactions: [{ type: "fire", key: "c", part: "body", command: "on" }],
      });
      removeItem("On");
      expect(await screen.findByText("Its uses go with it: 1 click.")).toBeDefined();
      fireEvent.click(findButton("Remove"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await client.schematics.symbols.retrieve(symbol.key);
        expect(saved.data.commands).toEqual([]);
        expect(saved.data.interactions).toEqual([]);
      });
    });

    // withFileDrag wraps the editor in a haul whose file drags the spec starts.
    const withFileDrag: typeof createConsoleWrapper = async (params) => {
      const { wrapper: Console, store } = await createConsoleWrapper(params);
      const wrapper = ({ children }: PropsWithChildren): ReactElement =>
        createElement(
          Console,
          null,
          createElement(Haul.Provider, null, createElement(FileDragSource), children),
        );
      return { wrapper, store };
    };

    it("drops the clicks of the old parts when a new drawing replaces them", async () => {
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("replaced"));
      const symbol = await client.schematics.symbols.create({
        ...payload,
        group: grp.key,
        data: {
          ...payload.data,
          parts: [BODY],
          states: [createState()],
          commands: [{ key: "on", name: "On", value: { type: "fixed", value: 1 } }],
          interactions: [
            { type: "fire", key: "c", part: "body", command: "on" },
            { type: "fire", key: "w", command: "on" },
          ],
        },
      });
      await renderModalOpener(
        Schematic.Symbol.Edit.useModal,
        [{ symbolKey: symbol.key, group: grp.key }],
        {
          client,
          additionalRegistry: theming.REGISTRY,
          bindings: BINDINGS,
          createWrapper: withFileDrag,
        },
      );
      await screen.findByText("No schematic uses this symbol yet");
      await screen.findByText("Body");
      const zone = document.querySelector<HTMLElement>(".console-schematic-file-drop");
      assertDefined(zone, "the preview has no drop zone");
      const next =
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
        '<circle id="dot" cx="5" cy="5" r="5" fill="#ff0000"/></svg>';
      startFileDrag();
      fireFileDrop(zone, [fakeFileEntry(createFile("valve.svg", next))]);
      await waitFor(() => expect(screen.queryByText("Body")).toBeNull());
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await retrieveStored(symbol.key);
        expect(saved.data.drawing.markup).toContain("dot");
        expect(saved.data.interactions).toEqual([
          { type: "fire", key: "w", command: "on" },
        ]);
      });
    });

    // fileDragOver starts a file drag over the drop zone of the editor and returns it.
    const fileDragOver = async (): Promise<HTMLElement> => {
      const zone = await waitFor(() => {
        const z = document.querySelector<HTMLElement>(".console-schematic-file-drop");
        assertDefined(z, "the editor has no drop zone");
        return z;
      });
      startFileDrag();
      fireEvent.dragEnter(zone, { dataTransfer: new DataTransfer() });
      return zone;
    };

    // The opaque canvas and card paint at level 0 of the zone, under the overlay.
    const overlayLevel = (zone: Element): number =>
      Number(getComputedStyle(zone, "::before").zIndex);

    it("draws the file drop highlight over the empty card", async () => {
      const grp = await createParentGroup();
      await renderModalOpener(Schematic.Symbol.Edit.useModal, [{ group: grp.key }], {
        client,
        additionalRegistry: theming.REGISTRY,
        bindings: BINDINGS,
        createWrapper: withFileDrag,
      });
      await screen.findByText(SYMBOL_FILE_DROP_PROMPT);
      const zone = await fileDragOver();
      expect(dropHighlight(zone)).toBe("strong");
      expect(overlayLevel(zone)).toBeGreaterThan(0);
    });

    it("draws the file drop highlight over the drawing", async () => {
      const grp = await createParentGroup();
      const symbol = await client.schematics.symbols.create({
        ...createSymbolPayload(uniqueName("highlight")),
        group: grp.key,
      });
      await renderModalOpener(
        Schematic.Symbol.Edit.useModal,
        [{ symbolKey: symbol.key, group: grp.key }],
        {
          client,
          additionalRegistry: theming.REGISTRY,
          bindings: BINDINGS,
          createWrapper: withFileDrag,
        },
      );
      await screen.findByText("Parts");
      const zone = await fileDragOver();
      expect(dropHighlight(zone)).toBe("strong");
      expect(overlayLevel(zone)).toBeGreaterThan(0);
    });

    const GO: schematic.symbol.Command = {
      key: "go",
      name: "Go",
      value: { type: "fixed", value: 0 },
    };

    // openFault opens a symbol with a Fault state on OK and Trip, and the command Go.
    const openFault = async (go: schematic.symbol.Command = GO) => {
      const enumeration = await client.enumerations.create({
        name: uniqueName("fault"),
        entries: [
          { key: "ok", value: 0, name: "OK" },
          { key: "trip", value: 2, name: "Trip" },
        ],
      });
      const fault = { ...createState(enumeration.key), key: "fault", name: "Fault" };
      return await openPainted({ states: [createState(), fault], commands: [go] });
    };

    // selectData shows the data tab and selects the state or command of name.
    const selectData = async (name: string): Promise<void> => {
      showTab("Data");
      await selectListItem(name);
      await expectHeading(name);
    };

    it("names an enumeration for a selected state", async () => {
      const enumeration = await client.enumerations.create({
        name: uniqueName("pump"),
        entries: [
          { key: "off", value: 0, name: "Off" },
          { key: "on", value: 1, name: "On" },
        ],
      });
      const symbol = await openPainted({
        states: [{ ...createState(), key: "fault", name: "Fault" }],
      });
      await selectData("Fault");
      await openSelect("Enumeration", getInspector());
      await pickOption(enumeration.name, "Search enumerations...");
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.states).toEqual([
          expect.objectContaining({ key: "fault", enumeration: enumeration.key }),
        ]),
      );
    });

    it("edits the state and the entry that a selected command sends", async () => {
      const symbol = await openFault();
      await selectData("Go");
      await pick("State", "Fault", getInspector());
      await pick("Fixed value", "Trip", getInspector());
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await client.schematics.symbols.retrieve(symbol.key);
        expect(saved.data.commands).toEqual([
          { ...GO, state: "fault", value: { type: "fixed", value: 2 } },
        ]);
      });
    });

    it("keeps No state under the states of a command during a search", async () => {
      await openFault();
      await selectData("Go");
      const states = await openSelect("State", getInspector());
      fireEvent.change(screen.getByPlaceholderText("Search states..."), {
        target: { value: "Fa" },
      });
      await waitFor(() =>
        expect(states.queryByRole("option", { name: "Active" })).toBeNull(),
      );
      expect(screen.getByRole("option", { name: "No state" })).toBeDefined();
    });

    it("sends 0 when the state of an ask command goes", async () => {
      const symbol = await openFault({ ...GO, state: "fault", value: { type: "ask" } });
      await selectData("Go");
      // The footer of a select pins No state outside its list box.
      await openSelect("State", getInspector());
      fireEvent.click(screen.getByRole("option", { name: "No state" }));
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await client.schematics.symbols.retrieve(symbol.key);
        expect(saved.data.commands).toEqual([GO]);
      });
    });

    it("shows the part again on a click of the part after a command", async () => {
      await openFault();
      await selectData("Go");
      showTab("Drawing");
      await selectTreeItem("Body");
      await expectPart("Body");
    });

    it("edits the values of a state that the state list picks", async () => {
      await openFault();
      await selectData("Fault");
      expect(
        await within(getStateStrip()).findByRole("button", { name: "State Fault" }),
      ).toBeDefined();
      expect(await getStripValue("Trip")).toBeDefined();
    });

    it("names the entry that a command sends on an enumeration state", async () => {
      await openFault({ ...GO, state: "fault", value: { type: "fixed", value: 2 } });
      showTab("Data");
      expect(
        await within(screen.getByRole("tabpanel")).findByText("Sends Trip"),
      ).toBeDefined();
    });

    it("moves the selection of a list and of the tree with the arrow keys", async () => {
      await openPainted({
        states: [createState()],
        commands: [GO, { ...GO, key: "stop", name: "Stop" }],
      });
      showTab("Data");
      focusClick(getListItem("Go"));
      await expectHeading("Go");
      pressKey("ArrowDown", "ArrowDown");
      expect(await expectHeading("Stop")).toBeDefined();
      showTab("Drawing");
      focusClick(await waitFor(() => getTreeItem("Body")));
      await expectPart("Body");
      pressKey("ArrowUp", "ArrowUp");
      await expectWhole();
    });

    it("rings the selected item of a focused list, or the list with none", async () => {
      await openPainted({
        states: [createState()],
        commands: [GO, { ...GO, key: "stop", name: "Stop" }],
      });
      showTab("Data");
      focusClick(getListItem("Go"));
      await expectHeading("Go");
      pressKey("ArrowDown", "ArrowDown");
      await expectHeading("Stop");
      const commands = getListOf(getListItem("Stop"));
      expect(document.activeElement).toBe(commands);
      expect(getComputedStyle(commands).outlineStyle).toBe("none");
      const selected = within(commands).getByRole("option", { selected: true });
      const ring = getComputedStyle(selected, "::before");
      expect([ring.borderTopStyle, ring.borderTopWidth]).toEqual(["solid", "1px"]);
      const states = getListOf(getListItem("Active"));
      // A focus by script matches :focus-visible.
      states.focus();
      const outline = getComputedStyle(states);
      expect([outline.outlineStyle, outline.outlineWidth]).toEqual(["solid", "1px"]);
    });

    it("lights only the item that the inspector shows", async () => {
      await openPainted({
        states: [createState(), { ...createState(), key: "fault", name: "Fault" }],
        commands: [GO],
      });
      const lit = () =>
        screen
          .getAllByRole("option", { hidden: true })
          .filter(
            (o) =>
              o.getAttribute("aria-selected") === "true" ||
              o.className.includes("lyra--hovered"),
          )
          .map((o) => o.textContent);
      // The pointer moves to each item, as a hover can outlast it.
      pointClick(screen.getByRole("tab", { name: "Data" }));
      focusClick(getListItem("Fault"));
      await expectHeading("Fault");
      expect(lit()).toEqual([expect.stringMatching(/^Fault/)]);
      focusClick(getListItem("Go"));
      await expectHeading("Go");
      expect(lit()).toEqual([expect.stringMatching(/^Go/)]);
      pointClick(screen.getByRole("tab", { name: "Drawing" }));
      focusClick(await waitFor(() => getTreeItem("Body")));
      await expectPart("Body");
      expect(lit()).toEqual([]);
    });

    const on = (key: string, value: number): schematic.symbol.Command => ({
      key,
      name: key,
      state: "active",
      value: { type: "fixed", value },
    });

    it("keeps a command that a toggle sends fixed on its state", async () => {
      await openPainted({
        states: [createState(), { ...createState(), key: "fault", name: "Fault" }],
        commands: [on("off", 0), on("on", 1)],
        interactions: [{ type: "next", key: "c", commands: ["off", "on"] }],
      });
      await selectData("on");
      expect(disabled(findButton("Ask"))).toBe(true);
      const states = await openSelect("State", getInspector());
      expect(names(states)).toEqual(["Active"]);
      expect(screen.queryByRole("option", { name: "No state" })).toBeNull();
      closeSelect();
      // Off sends Base, so On cannot.
      expect(names(await openSelect("Fixed value", getInspector()))).toEqual([
        "Active",
      ]);
    });

    it("leaves out an entry that matches the value of the other command", async () => {
      const enumeration = await client.enumerations.create({
        name: uniqueName("valve"),
        entries: [
          { key: "closed", value: 0, name: "Closed" },
          { key: "open", value: 1, name: "Open" },
          { key: "wide", value: 2, name: "Wide" },
        ],
      });
      const send = (key: string, value: number): schematic.symbol.Command => ({
        key,
        name: key,
        state: "active",
        value: { type: "fixed", value },
      });
      await openPainted({
        states: [
          {
            type: "enumeration",
            key: "active",
            name: "Active",
            enumeration: enumeration.key,
            match: { type: "within", bounds: { lower: 1, upper: 3 } },
            default: 0,
          },
        ],
        commands: [send("close", 0), send("open", 1)],
        interactions: [{ type: "next", key: "c", commands: ["close", "open"] }],
      });
      await selectData("close");
      // Open and Wide both read as 1 on the state, and Open sends 1.
      expect(names(await openSelect("Fixed value", getInspector()))).toEqual([
        "Closed",
      ]);
    });

    it("keeps a taken value that the command sends in its select", async () => {
      // With no entries, Off has a number field until an edit adds the entries.
      const valve = await client.enumerations.create({
        name: uniqueName("valve"),
        entries: [],
      });
      await openPainted({
        states: [createState(valve.key)],
        commands: [on("off", 0), on("on", 1)],
        interactions: [{ type: "next", key: "c", commands: ["off", "on"] }],
      });
      await selectData("off");
      const input = within(getInspector()).getByRole<HTMLInputElement>("textbox");
      fireEvent.change(input, { target: { value: "1" } });
      fireEvent.blur(input);
      await client.enumerations.dispatch(
        valve.key,
        enumeration.set({
          path: ["entries"],
          value: [
            { key: "closed", value: 0, name: "Closed", abnormal: false },
            { key: "open", value: 1, name: "Open", abnormal: false },
          ],
        }),
      );
      expect(
        await within(getInspector()).findByRole("button", { name: "Fixed value Open" }),
      ).toBeDefined();
      expect(
        within(getInspector()).getByText(
          "The other command of its toggle sends this value.",
        ),
      ).toBeDefined();
      expect(names(await openSelect("Fixed value", getInspector()))).toEqual([
        "Closed",
        "Open",
      ]);
    });

    it("shows an error for a number that the other command sends", async () => {
      const send = (key: string, value: number): schematic.symbol.Command => ({
        key,
        name: key,
        state: "tank",
        value: { type: "fixed", value },
      });
      await openPainted({
        states: [
          createState(),
          {
            type: "number",
            key: "tank",
            name: "Tank",
            bounds: { lower: 0, upper: 100 },
          },
        ],
        commands: [send("drain", 0), send("fill", 40)],
        interactions: [{ type: "next", key: "c", commands: ["drain", "fill"] }],
      });
      await selectData("drain");
      const input = within(getInspector()).getByRole<HTMLInputElement>("textbox");
      fireEvent.change(input, { target: { value: "40" } });
      fireEvent.blur(input);
      expect(
        await within(getInspector()).findByText(
          "The other command of its toggle sends this value.",
        ),
      ).toBeDefined();
      expect(input.value).toBe("40");
    });

    it("saves a command that asks for a value", async () => {
      const symbol = await openPainted({
        states: [createState()],
        commands: [
          {
            key: "set",
            name: "Set",
            state: "active",
            value: { type: "fixed", value: 0 },
          },
        ],
      });
      await selectData("Set");
      fireEvent.click(within(getInspector()).getByRole("button", { name: "Ask" }));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.commands).toEqual([
          { key: "set", name: "Set", state: "active", value: { type: "ask" } },
        ]),
      );
    });

    it("saves the number that a command sends on a number state", async () => {
      const symbol = await openPainted({
        states: [
          createState(),
          {
            type: "number",
            key: "tank",
            name: "Tank",
            bounds: { lower: 0, upper: 100 },
          },
        ],
        commands: [
          {
            key: "top",
            name: "Top up",
            state: "tank",
            value: { type: "fixed", value: 0 },
          },
        ],
      });
      await selectData("Top up");
      const input = within(getInspector()).getByRole("textbox");
      fireEvent.change(input, { target: { value: "40" } });
      fireEvent.blur(input);
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.commands).toEqual([
          {
            key: "top",
            name: "Top up",
            state: "tank",
            value: { type: "fixed", value: 40 },
          },
        ]),
      );
    });

    it("drops the selection of a removed command", async () => {
      await openPainted({
        states: [createState()],
        commands: [
          { key: "command-1", name: "Command 1", value: { type: "fixed", value: 0 } },
        ],
      });
      await selectData("Command 1");
      removeItem("Command 1");
      await expectWhole();
      addItem("command");
      await awaitTextEditingElement();
      const inspector = within(getInspector());
      expect(inspector.queryByRole("heading", { name: "Command 1" })).toBeNull();
      expect(inspector.getByLabelText("Symbol name")).toBeDefined();
    });

    it("starts a fixed value at the default of a new state", async () => {
      const enumeration = await client.enumerations.create({
        name: uniqueName("mode"),
        entries: [
          { key: "one", value: 1, name: "One" },
          { key: "two", value: 2, name: "Two" },
        ],
      });
      const mode = {
        ...createState(enumeration.key),
        key: "mode",
        name: "Mode",
        default: 2,
      };
      const symbol = await openPainted({
        states: [createState(), mode],
        commands: [GO],
      });
      await selectData("Go");
      await pick("State", "Mode", getInspector());
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await client.schematics.symbols.retrieve(symbol.key);
        expect(saved.data.commands).toEqual([
          { ...GO, state: "mode", value: { type: "fixed", value: 2 } },
        ]);
      });
    });

    it("shows the whole drawing again on a click of it after a command", async () => {
      await openFault();
      await selectData("Go");
      showTab("Drawing");
      await selectTreeItem("Whole drawing");
      await expectWhole();
    });

    const savedClicks = async (key: schematic.symbol.Key) =>
      (await client.schematics.symbols.retrieve(key)).data.interactions;

    it("sends the first command on a click set to Send", async () => {
      const stop = { ...GO, key: "stop", name: "Stop" };
      const symbol = await openPainted({
        states: [createState()],
        commands: [GO, stop],
      });
      fireEvent.click(getChoice("On click", "Send"));
      expect(
        await within(getInspector()).findByRole("button", { name: "Command Go" }),
      ).toBeDefined();
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedClicks(symbol.key)).toEqual([
          { type: "fire", key: expect.any(String), part: "body", command: "go" },
        ]),
      );
    });

    it("sends another command from a click that the inspector picks", async () => {
      const stop = { ...GO, key: "stop", name: "Stop" };
      const symbol = await openPainted({
        states: [createState()],
        commands: [GO, stop],
        interactions: [{ type: "fire", key: "c", part: "body", command: "go" }],
      });
      await pick("Command", "Stop", getInspector());
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedClicks(symbol.key)).toEqual([
          { type: "fire", key: "c", part: "body", command: "stop" },
        ]),
      );
    });

    it("removes a click set to Nothing", async () => {
      const symbol = await openPainted({
        states: [createState()],
        commands: [GO],
        interactions: [{ type: "fire", key: "c", part: "body", command: "go" }],
      });
      fireEvent.click(getChoice("On click", "Nothing"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () => expect(await savedClicks(symbol.key)).toEqual([]));
    });

    it("removes the click on a part with the part", async () => {
      const symbol = await openPainted({
        states: [createState()],
        commands: [GO],
        interactions: [{ type: "fire", key: "c", part: "body", command: "go" }],
      });
      fireEvent.click(
        within(getTreeItem("Body")).getByRole("button", { name: "Remove Body" }),
      );
      await expectWhole();
      fireEvent.click(findButton("Save"));
      await waitFor(async () => expect(await savedClicks(symbol.key)).toEqual([]));
    });

    it("offers to add a command on a click with none to send", async () => {
      await openPainted({ states: [createState()] });
      expect(disabled(getChoice("On click", "Send"))).toBe(true);
      expect(disabled(getChoice("On click", "Toggle"))).toBe(true);
      expect(
        within(getInspector()).getByText("A click sends a command."),
      ).toBeDefined();
      fireEvent.click(
        within(getInspector()).getByRole("button", { name: "Add command" }),
      );
      expect(await expectHeading("Command 1")).toBeDefined();
      expect(
        screen.getByRole("tab", { name: "Data" }).getAttribute("aria-selected"),
      ).toBe("true");
    });

    it("toggles a click between two commands on one state", async () => {
      const symbol = await openPainted({
        states: [createState()],
        commands: [on("off", 0), on("on", 1)],
        interactions: [{ type: "fire", key: "c", part: "body", command: "off" }],
      });
      fireEvent.click(getChoice("On click", "Toggle"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedClicks(symbol.key)).toEqual([
          { type: "next", key: "c", part: "body", commands: ["off", "on"] },
        ]),
      );
    });

    // openToggle opens a symbol whose whole drawing toggles between commands, and
    // selects the whole drawing.
    const openToggle = async (
      commands: schematic.symbol.Command[],
      toggled: [string, string],
    ) => {
      const symbol = await openPainted({
        states: [createState()],
        commands,
        interactions: [{ type: "next", key: "c", commands: toggled }],
      });
      await selectTreeItem("Whole drawing");
      await expectWhole();
      return symbol;
    };

    const THREE = [on("off", 0), on("on", 1), on("full", 2)];

    it("pairs a new first command with its first partner", async () => {
      const symbol = await openToggle(THREE, ["off", "on"]);
      await pick("First command", "on", getInspector());
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedClicks(symbol.key)).toEqual([
          { type: "next", key: "c", commands: ["on", "off"] },
        ]),
      );
    });

    it("keeps the second command when it pairs with a new first command", async () => {
      const symbol = await openToggle(THREE, ["off", "full"]);
      await pick("First command", "on", getInspector());
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedClicks(symbol.key)).toEqual([
          { type: "next", key: "c", commands: ["on", "full"] },
        ]),
      );
    });

    it("toggles to the second command that the inspector picks", async () => {
      const symbol = await openToggle(THREE, ["off", "on"]);
      await pick("Second command", "full", getInspector());
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedClicks(symbol.key)).toEqual([
          { type: "next", key: "c", commands: ["off", "full"] },
        ]),
      );
    });

    it("sends one command again from a toggle click", async () => {
      const symbol = await openToggle([on("off", 0), on("on", 1)], ["off", "on"]);
      fireEvent.click(getChoice("On click", "Send"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedClicks(symbol.key)).toEqual([
          { type: "fire", key: "c", command: "off" },
        ]),
      );
    });

    it("turns off a toggle for a command with no partner", async () => {
      await openPainted({
        states: [createState()],
        commands: [GO],
        interactions: [{ type: "fire", key: "c", part: "body", command: "go" }],
      });
      expect(disabled(getChoice("On click", "Toggle"))).toBe(true);
      expect(disabled(getChoice("On click", "Send"))).toBe(false);
    });

    it("lists only the commands that pair in a toggle", async () => {
      await openToggle([on("off", 0), on("on", 1), GO], ["off", "on"]);
      expect(names(await openSelect("First command", getInspector()))).toEqual([
        "off",
        "on",
      ]);
      closeSelect();
      // The second command takes only the partner of Off.
      expect(names(await openSelect("Second command", getInspector()))).toEqual(["on"]);
    });

    it("clears the hide of a part at a value and keeps the value picked", async () => {
      const symbol = await openPainted({
        states: [createState()],
        looks: [{ key: "hide", part: "body", when: atBase, hidden: true }],
      });
      await pickValue("Base");
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(false));
      fireEvent.click(getCheckbox("Visible"));
      await waitFor(() => expect(getCheckbox("Visible").checked).toBe(true));
      expect(pressed(await getStripValue("Base"))).toBe(true);
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([]),
      );
    });

    it("sets the blink and motion of a part at one value of a state", async () => {
      const all: schematic.symbol.Look = {
        key: "all",
        when: atActive,
        blink: { period: 1e9 },
      };
      const symbol = await openPainted({
        states: [createState()],
        looks: [all],
      });
      await pickValue("Active");
      await waitFor(() => expect(getCheckbox("Blink").checked).toBe(true));
      expect(getCheckbox("Blink").disabled).toBe(true);
      await pickValue("Base");
      await waitFor(() => expect(getCheckbox("Blink").checked).toBe(false));
      fireEvent.click(getCheckbox("Blink"));
      await waitFor(() => expect(getCheckbox("Blink").checked).toBe(true));
      fireEvent.click(getChoice("Motion", "Spin"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([
          all,
          {
            key: expect.any(String),
            part: "body",
            when: atBase,
            blink: expect.any(Object),
            motion: expect.objectContaining({ type: "spin" }),
          },
        ]),
      );
    });

    it("fits the motion picker in the inspector", async () => {
      await openPainted({ states: [createState()] });
      const right = getInspector().getBoundingClientRect().right;
      expect(
        getChoice("Motion", "Flow").getBoundingClientRect().right,
      ).toBeLessThanOrEqual(right);
    });

    it("shows a motion that follows a value and replaces it with a loop", async () => {
      const level: schematic.symbol.Look = {
        key: "level",
        part: "body",
        motion: { type: "level", state: "tank", side: "bottom" },
      };
      const symbol = await openPainted({
        states: [
          { type: "number", key: "tank", name: "Tank", bounds: { lower: 0, upper: 1 } },
        ],
        looks: [level],
      });
      expect(pressed(getChoice("Motion", "Fill"))).toBe(true);
      expect(disabled(getChoice("Motion", "Fill"))).toBe(true);
      fireEvent.click(getChoice("Motion", "Spin"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([
          { ...level, motion: expect.objectContaining({ type: "spin" }) },
        ]),
      );
    });

    const RED_AT_BASE: schematic.symbol.Look = {
      key: "red",
      part: "body",
      when: atBase,
      fill: { type: "color", value: { type: "fixed", value: RED } },
    };

    it("keeps the value picked when the last paint of a part at it is cleared", async () => {
      const symbol = await openPainted({
        states: [createState()],
        looks: [RED_AT_BASE],
      });
      await pickValue("Base");
      fireEvent.click(
        (await openPaint("Fill")).getByRole("menuitem", { name: "Drawing" }),
      );
      expect(pressed(await getStripValue("Base"))).toBe(true);
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([]),
      );
    });

    it("picks a value that changes a field, and resets the field there", async () => {
      const symbol = await openPainted({
        states: [createState()],
        looks: [RED_AT_BASE],
      });
      expect(screen.queryByRole("button", { name: "Reset Fill" })).toBeNull();
      fireEvent.click(within(getInspector()).getByRole("button", { name: "Base" }));
      await waitFor(async () =>
        expect(pressed(await getStripValue("Base"))).toBe(true),
      );
      fireEvent.click(await screen.findByRole("button", { name: "Reset Fill" }));
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "Reset Fill" })).toBeNull(),
      );
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([]),
      );
    });

    it("shows the paint of the whole drawing at a value", async () => {
      await openPainted({
        states: [createState()],
        looks: [{ key: "node", when: atBase, fill: { type: "node" } }],
      });
      await pickValue("Base");
      await waitFor(() => expect(queryIcon(getPaint("Fill"), "node")).not.toBeNull());
    });

    it("starts a picked color from the color of the drawing", async () => {
      const symbol = await openPainted({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
            '<rect id="a" width="10" height="10" fill="#2fb36b"/></svg>',
        },
      });
      fireEvent.click(
        (await openPaint("Fill")).getByRole("menuitem", { name: "Color" }),
      );
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await retrieveStored(symbol.key);
        expect(saved.data.looks.find((l) => l.part === "body")?.fill).toEqual({
          type: "color",
          value: { type: "fixed", value: GREEN },
        });
      });
    });

    // LEVEL_OF_TWO gives Body a level motion over two shapes, which a fill cannot draw.
    const LEVEL_OF_TWO: Partial<schematic.symbol.Spec> = {
      drawing: {
        type: "svg",
        markup:
          '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10">' +
          '<rect id="a" width="10" height="10"/>' +
          '<rect id="b" x="10" width="10" height="10"/></svg>',
      },
      parts: [{ ...BODY, selectors: ["#a", "#b"] }],
      states: [
        { type: "number", key: "tank", name: "Tank", bounds: { lower: 0, upper: 1 } },
      ],
      looks: [
        {
          key: "level",
          part: "body",
          motion: { type: "level", state: "tank", side: "bottom" },
        },
      ],
    };

    const SHAPES_ISSUE = "Fill motion needs one shape or group";

    it("selects the part when a save meets a level motion of two shapes", async () => {
      await openPainted(LEVEL_OF_TWO);
      await selectTreeItem("Whole drawing");
      await expectWhole();
      expect(disabled(findButton("Save"))).toBe(false);
      fireEvent.click(findButton("Save"));
      await expectPart("Body");
      expect(screen.getByText(SHAPES_ISSUE)).toBeDefined();
      fireEvent.click(getChoice("Motion", "Spin"));
      await waitFor(() => expect(screen.queryByText(SHAPES_ISSUE)).toBeNull());
    });

    it("selects the part before it asks to save a symbol in use", async () => {
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("tank"));
      const symbol = await client.schematics.symbols.create({
        ...payload,
        group: grp.key,
        data: { ...payload.data, ...LEVEL_OF_TWO },
      });
      const project = await client.projects.create({ name: uniqueName("project") });
      await client.schematics.create({
        project: project.key,
        name: uniqueName("plant"),
        nodes: [
          {
            key: "tank",
            name: "Tank 1",
            position: { x: 0, y: 0 },
            zIndex: 0,
            config: schematic.nodeConfigZ.parse({
              variant: "symbol",
              spec: { type: "custom", key: symbol.key },
            }),
          },
        ],
      });
      await renderEditor(symbol.key, grp.key);
      await waitFor(() => expect(findButton("Save").disabled).toBe(false));
      await expectWhole();
      addItem("command");
      await awaitTextEditingElement();
      fireEvent.click(findButton("Save"));
      await expectPart("Body");
      expect(screen.getByText(SHAPES_ISSUE)).toBeDefined();
      expect(screen.queryByText(`Save the changes to ${symbol.name}?`)).toBeNull();
    });

    it("saves once the level motion that replaces a clip-path goes", async () => {
      const symbol = await openPainted({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
            '<rect id="a" width="10" height="10" clip-path="inset(1px)"/></svg>',
        },
        states: [
          { type: "number", key: "tank", name: "Tank", bounds: { lower: 0, upper: 1 } },
        ],
        looks: [
          {
            key: "level",
            part: "body",
            motion: { type: "level", state: "tank", side: "bottom" },
          },
        ],
      });
      const reason = "Fill motion replaces a clip-path";
      expect(screen.getByText(reason)).toBeDefined();
      fireEvent.click(getChoice("Motion", "None"));
      await waitFor(() => expect(screen.queryByText(reason)).toBeNull());
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([]),
      );
    });

    const TWO_RECTS =
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10">' +
      '<rect id="a" width="10" height="10"/><rect id="b" x="10" width="10" height="10"/>' +
      "</svg>";

    const GROUPED =
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10">' +
      '<g id="g"><rect id="c" width="10" height="10"/>' +
      '<rect id="d" x="10" width="10" height="10"/></g></svg>';

    // clickShape clicks a shape of the preview once it draws.
    const clickShape = async (
      selector: string,
      init: MouseEventInit = {},
    ): Promise<void> => {
      fireEvent.click(await waitFor(() => getPreviewShape(selector)), init);
    };

    // openShapeMenu right-clicks a shape under the pointer, which opens the menu of the
    // canvas.
    const openShapeMenu = async (selector: string): Promise<void> => {
      const shape = await waitFor(() => getPreviewShape(selector));
      fireEvent.mouseMove(shape);
      fireEvent.contextMenu(shape);
    };

    // findCanvasItem finds an item of the menu of the canvas. The inspector also lists
    // the actions of a selection as menu items.
    const findCanvasItem = async (name: string | RegExp): Promise<HTMLElement> =>
      await within(await screen.findByRole("menu")).findByRole("menuitem", { name });

    // clickCanvas clicks the canvas around the drawing.
    const clickCanvas = (): void => {
      const canvas = getPreviewTransformWrapper(document.body).parentElement;
      assertDefined(canvas, "the preview has no canvas");
      fireEvent.click(canvas);
    };

    const savedParts = async (key: schematic.symbol.Key) =>
      (await retrieveStored(key)).data.parts;

    it("draws no fill on a shape that has none, and fills it from a fill look", async () => {
      await openPainted({
        drawing: { type: "svg", markup: TWO_RECTS },
        looks: [
          {
            key: "red",
            part: "body",
            fill: {
              type: "color",
              value: { type: "fixed", value: color.construct("#ff0000") },
            },
          },
        ],
      });
      await waitFor(() =>
        expect(getComputedStyle(getPreviewShape("#a")).fill).toBe("rgb(255, 0, 0)"),
      );
      expect(getComputedStyle(getPreviewShape("#b")).fill).toBe("none");
    });

    it("marks the shapes of the selected part in the preview", async () => {
      await openPainted({ drawing: { type: "svg", markup: TWO_RECTS } });
      await waitFor(() => expect(isShapeMarked(getPreviewShape("#a"))).toBe(true));
      expect(isShapeMarked(getPreviewShape("#b"))).toBe(false);
      await selectTreeItem("Whole drawing");
      await waitFor(() => expect(isShapeMarked(getPreviewShape("#a"))).toBe(false));
    });

    it("selects a shape in no part on a click", async () => {
      await openDrawing(TWO_RECTS);
      await clickShape("#b");
      expect(await expectHeading("B")).toBeDefined();
      expect(within(getInspector()).getByText("In no part")).toBeDefined();
    });

    it("should keep the place of the actions on a shape when they start to scroll", async () => {
      await openDrawing(TWO_RECTS);
      await clickShape("#b");
      await expectHeading("B");
      const [item] = within(getInspector()).getAllByRole("menuitem");
      const box = item.closest<HTMLElement>(".console-symbol-inspector__actions");
      assertDefined(box, "the item is in no list of actions");
      const { fits, scrolls } = scrollGaps(item, box);
      expect(scrolls).toEqual(fits);
      expect(fits.right).toBe(fits.left);
    });

    it("selects the part of a shape clicked with the whole drawing selected", async () => {
      const symbol = await openPainted({ drawing: { type: "svg", markup: TWO_RECTS } });
      await selectTreeItem("Whole drawing");
      await expectWhole();
      await clickShape("#a");
      await expectPart("Body");
      fireEvent.click(findButton("Save"));
      await waitFor(async () => expect(await savedParts(symbol.key)).toEqual([BODY]));
    });

    it("adds a shape on a click with Shift, and takes it out on one with Command", async () => {
      await openPainted({ drawing: { type: "svg", markup: TWO_RECTS } });
      await clickShape("#a");
      await expectPart("Body");
      await clickShape("#b", { shiftKey: true });
      expect(await expectHeading("2 shapes")).toBeDefined();
      expect(within(getInspector()).getByText("Body, no part")).toBeDefined();
      await clickShape("#b", { metaKey: true });
      await expectPart("Body");
    });

    it("leaves the selection alone on a Control click on macOS", async () => {
      await openPainted(
        { drawing: { type: "svg", markup: TWO_RECTS } },
        undefined,
        "macOS",
      );
      await clickShape("#a");
      await expectPart("Body");
      await clickShape("#b", { ctrlKey: true });
      await clickShape("#b", { metaKey: true });
      expect(await expectHeading("2 shapes")).toBeDefined();
    });

    it("selects the shape inside the group of a part on a double click", async () => {
      const symbol = await openPainted({
        drawing: { type: "svg", markup: GROUPED },
        parts: [{ ...BODY, selectors: ["#g"] }],
      });
      await selectTreeItem("Whole drawing");
      await expectWhole();
      await clickShape("#c", { detail: 1 });
      await waitFor(() => expect(isShapeMarked(getPreviewShape("#g"))).toBe(true));
      expect(isShapeMarked(getPreviewShape("#c"))).toBe(false);
      await clickShape("#c", { detail: 2 });
      await waitFor(() => expect(isShapeMarked(getPreviewShape("#c"))).toBe(true));
      expect(isShapeMarked(getPreviewShape("#g"))).toBe(false);
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedParts(symbol.key)).toEqual([{ ...BODY, selectors: ["#g"] }]),
      );
    });

    it("selects the whole drawing on a click of the canvas around it", async () => {
      await openPainted({ drawing: { type: "svg", markup: TWO_RECTS } });
      clickCanvas();
      await expectWhole();
    });

    it("keeps the selection when a Shift+drag pan ends on a shape", async () => {
      const symbol = await openPainted({ drawing: { type: "svg", markup: TWO_RECTS } });
      const shape = await waitFor(() => getPreviewShape("#b"));
      const press = { button: 0, shiftKey: true, clientX: 100, clientY: 100 };
      const release = { shiftKey: true, clientX: 120, clientY: 130 };
      fireEvent.mouseDown(shape, press);
      fireEvent.mouseMove(shape, release);
      fireEvent.mouseUp(shape, release);
      fireEvent.click(shape, release);
      await expectPart("Body");
      expect(
        within(getInspector()).queryByRole("heading", { name: "2 shapes" }),
      ).toBeNull();
      fireEvent.click(findButton("Save"));
      await waitFor(async () => expect(await savedParts(symbol.key)).toEqual([BODY]));
    });

    it("redraws the box of a small shape that a value hides or shows", async () => {
      await openPainted({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">' +
            '<rect id="a" width="100" height="100"/>' +
            '<circle id="dot" cx="50" cy="50" r="0.5"/></svg>',
        },
        parts: [BODY, { key: "dot", name: "Dot", selectors: ["#dot"] }],
        states: [createState()],
        looks: [{ key: "hide", part: "dot", when: atActive, hidden: true }],
      });
      await waitFor(() => expect(getPreviewHitBoxes()).toHaveLength(1));
      await pickValue("Active");
      await waitFor(() => expect(getPreviewHitBoxes()).toHaveLength(0));
      await pickValue("Base");
      await waitFor(() => expect(getPreviewHitBoxes()).toHaveLength(1));
    });

    it("keeps a shape of no part when Control adds a part in the tree", async () => {
      await openPainted({
        drawing: { type: "svg", markup: TWO_RECTS },
        parts: [BODY, { key: "lamp", name: "Lamp", selectors: [] }],
      });
      await clickShape("#b");
      await expectHeading("B");
      fireEvent.click(getTreeItem("Lamp"), { ctrlKey: true });
      expect(await expectHeading("1 part, 1 shape")).toBeDefined();
      expect(within(getInspector()).getByText("Lamp, no part")).toBeDefined();
    });

    it("closes at once on Cancel when shapes were only selected", async () => {
      // The circle has no name, which the editor gives it on load.
      await openDrawing(
        TWO_RECTS.replace("</svg>", '<circle cx="15" cy="5" r="2"/></svg>'),
      );
      await clickShape("#a");
      await expectHeading("A");
      await clickShape("circle", { shiftKey: true });
      await expectHeading("2 shapes");
      clickCanvas();
      await expectWhole();
      fireEvent.click(findButton("Cancel"));
      await expectClosed();
    });

    it("makes a part of a shape from the menu of the canvas", async () => {
      const symbol = await openDrawing(TWO_RECTS);
      await openShapeMenu("#b");
      expect(await expectHeading("B")).toBeDefined();
      // A shape of no part also shows its actions in the inspector.
      const make = await waitFor(() => {
        const item = screen
          .getAllByRole("menuitem", { name: /^Make part/ })
          .find((el) => !getInspector().contains(el));
        assertDefined(item, "the canvas menu has no Make part");
        return item;
      });
      fireEvent.click(make);
      await keepNewName();
      await expectPart("B");
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedParts(symbol.key)).toEqual([
          { key: expect.any(String), name: "B", selectors: ["#b"] },
        ]),
      );
    });

    it("makes a part of the clicked shape of a group on Control+G", async () => {
      const symbol = await openDrawing(GROUPED);
      await clickShape("#c");
      await expectHeading("C");
      pressGroup();
      await keepNewName();
      await expectPart("C");
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedParts(symbol.key)).toEqual([
          { key: expect.any(String), name: "C", selectors: ["#c"] },
        ]),
      );
    });

    it("names an unnamed shape in the drawing when Control+G makes a part of it", async () => {
      const symbol = await openDrawing(
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
          '<rect data-region-id="region-1" width="10" height="10" fill="#ffffff"/>' +
          '<circle cx="5" cy="5" r="2" fill="#000000"/></svg>',
      );
      await clickShape("circle");
      await expectHeading("Circle 1");
      pressGroup();
      await keepNewName();
      await expectPart("Circle 1");
      fireEvent.click(findButton("Save"));
      await waitFor(async () => {
        const saved = await retrieveStored(symbol.key);
        expect(saved.data.parts).toEqual([
          {
            key: expect.any(String),
            name: "Circle 1",
            selectors: ['[data-region-id="region-2"]'],
          },
        ]);
        expect(saved.data.drawing.markup).toContain(
          '<circle cx="5" cy="5" r="2" fill="#000000" data-region-id="region-2"/>',
        );
      });
    });

    it("takes a group out of its part from the menu of the canvas", async () => {
      const symbol = await openPainted({
        drawing: { type: "svg", markup: GROUPED },
        parts: [{ ...BODY, selectors: ["#g"] }],
      });
      await clickShape("#c");
      await openShapeMenu("#c");
      fireEvent.click(await findCanvasItem("Remove from Body"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedParts(symbol.key)).toEqual([{ ...BODY, selectors: [] }]),
      );
    });

    it("keeps the shape of a group picked on a double click on a right click", async () => {
      await openPainted({
        drawing: { type: "svg", markup: GROUPED },
        parts: [{ ...BODY, selectors: ["#g"] }],
      });
      await clickShape("#c", { detail: 2 });
      await waitFor(() => expect(isShapeMarked(getPreviewShape("#c"))).toBe(true));
      await openShapeMenu("#c");
      await findCanvasItem("Remove from Body");
      expect(isShapeMarked(getPreviewShape("#c"))).toBe(true);
      expect(isShapeMarked(getPreviewShape("#g"))).toBe(false);
    });

    it("keeps a selected group on a right click on a shape inside it", async () => {
      await openPainted({ drawing: { type: "svg", markup: GROUPED } });
      await clickShape("#c");
      await openShapeMenu("#c");
      fireEvent.click(await findCanvasItem("Select parent group"));
      expect(await expectHeading("Group 1")).toBeDefined();
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
      await openShapeMenu("#c");
      await findCanvasItem(/^Make part/);
      expect(await expectHeading("Group 1")).toBeDefined();
      expect(isShapeMarked(getPreviewShape("#c"))).toBe(false);
    });

    it("keeps the part of a span picked on a right click on its text", async () => {
      await openPainted({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10">' +
            '<text id="t" y="8"><tspan id="s">Tank</tspan></text></svg>',
        },
        parts: [{ ...BODY, selectors: ["#s"] }],
      });
      await selectTreeItem("Body");
      await expectPart("Body");
      await openShapeMenu("#t");
      await findCanvasItem("Remove part");
      await expectPart("Body");
    });

    it("selects the text of a span clicked", async () => {
      await openDrawing(
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10">' +
          '<text id="t" y="8"><tspan id="s">Tank</tspan></text></svg>',
      );
      await clickShape("#s");
      expect(await expectHeading("T")).toBeDefined();
    });

    it("keeps the filter of the drawing on a shape at rest", async () => {
      await openPainted({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10">' +
            '<defs><filter id="f"><feGaussianBlur stdDeviation="1"/></filter></defs>' +
            '<rect id="a" width="10" height="10"/>' +
            '<rect id="b" x="10" width="10" height="10" filter="url(#f)"/></svg>',
        },
      });
      await waitFor(() =>
        expect(getComputedStyle(getPreviewShape("#b")).filter).toContain("url("),
      );
    });

    it("keeps the filter that a style sets on a shape at rest", async () => {
      await openPainted({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10">' +
            '<defs><filter id="f"><feGaussianBlur stdDeviation="1"/></filter></defs>' +
            '<rect id="a" width="10" height="10"/>' +
            '<rect id="b" x="10" width="10" height="10" style="filter:url(#f)"/></svg>',
        },
      });
      await waitFor(() =>
        expect(getComputedStyle(getPreviewShape("#b")).filter).toContain("url("),
      );
    });

    it("keeps the filter of the drawing on a selected shape", async () => {
      await openPainted({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
            '<defs><filter id="f"><feGaussianBlur stdDeviation="1"/></filter></defs>' +
            '<rect id="b" width="10" height="10" filter="url(#f)"/></svg>',
        },
        parts: [{ ...BODY, selectors: ["#b"] }],
      });
      await waitFor(() => {
        const { filter } = getComputedStyle(getPreviewShape("#b"));
        expect(filter).toContain("url(");
        expect(filter).toContain("drop-shadow");
      });
    });

    it("marks a selected shape whose style sets a filter", async () => {
      await openPainted({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
            '<defs><filter id="f"><feGaussianBlur stdDeviation="1"/></filter></defs>' +
            '<rect id="b" width="10" height="10" style="filter:url(#f)"/></svg>',
        },
        parts: [{ ...BODY, selectors: ["#b"] }],
      });
      await waitFor(() => {
        const { filter } = getComputedStyle(getPreviewShape("#b"));
        expect(filter).toContain("url(");
        expect(filter).toContain("drop-shadow");
      });
    });

    it("marks a selected group and not each shape inside it", async () => {
      await openPainted({
        drawing: { type: "svg", markup: GROUPED },
        parts: [{ ...BODY, selectors: ["#g"] }],
      });
      await waitFor(() =>
        expect(getComputedStyle(getPreviewShape("#g")).filter).toContain("drop-shadow"),
      );
      expect(getComputedStyle(getPreviewShape("#c")).filter).not.toContain(
        "drop-shadow",
      );
    });

    it("keeps the mark of a filled selected shape under the pointer", async () => {
      await fitViewport();
      await openPainted({
        drawing: {
          type: "svg",
          markup: GROUPED.replace('id="c"', 'id="c" fill="red"'),
        },
        parts: [{ ...BODY, selectors: ["#c"] }],
      });
      const shape = getPreviewShape("#c");
      await userEvent.hover(shape);
      await waitFor(() => {
        const { filter } = getComputedStyle(shape);
        expect(filter).toContain("drop-shadow");
        expect(filter).toContain("brightness(1.3)");
      });
    });

    it("selects the part that holds the group of a shape clicked", async () => {
      await openPainted({
        drawing: { type: "svg", markup: GROUPED },
        parts: [{ ...BODY, selectors: ["#g"] }],
      });
      await selectTreeItem("Whole drawing");
      await expectWhole();
      await clickShape("#c");
      await expectPart("Body");
      expect(within(getInspector()).getByText("2 shapes")).toBeDefined();
    });

    it("selects the part that holds the group of a clicked shape from another part", async () => {
      const symbol = await openPainted({
        drawing: {
          type: "svg",
          markup: GROUPED.replace("</svg>", '<rect id="e" y="10" width="10"/></svg>'),
        },
        parts: [
          { ...BODY, selectors: ["#e"] },
          { key: "pump", name: "Pump", selectors: ["#g"] },
        ],
      });
      await clickShape("#c");
      await expectPart("Pump");
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedParts(symbol.key)).toEqual([
          { ...BODY, selectors: ["#e"] },
          { key: "pump", name: "Pump", selectors: ["#g"] },
        ]),
      );
    });

    it("copies the names of the selected parts as text", async () => {
      let statuses: Status.NotificationSpec[] = [];
      await openPainted(
        { parts: [BODY, { key: "lamp", name: "Lamp", selectors: [] }] },
        createElement(CaptureStatuses, { onStatuses: (s) => (statuses = s) }),
      );
      fireEvent.click(getTreeItem("Lamp"), { ctrlKey: true });
      await expectHeading("2 parts");
      const clipboardData = new DataTransfer();
      const setData = vi.spyOn(clipboardData, "setData");
      expect(fireEvent.copy(getTreeItem("Lamp"), { clipboardData })).toBe(false);
      expect(setData).toHaveBeenCalledWith("text/plain", "Body\nLamp");
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            variant: "success",
            message: "Copied 2 names to clipboard",
          }),
        ),
      );
    });

    it("merges a part into another from the menu of the tree", async () => {
      const symbol = await openPainted({
        drawing: { type: "svg", markup: TWO_RECTS },
        parts: [BODY, { key: "lamp", name: "Lamp", selectors: ["#b"] }],
      });
      await selectTreeItem("Lamp");
      await expectPart("Lamp");
      await openContextMenu(() => getTreeItem("Lamp"));
      const targets = within(await openSubmenu("Merge into"));
      fireEvent.click(targets.getByRole("menuitem", { name: "Body" }));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedParts(symbol.key)).toEqual([
          { ...BODY, selectors: ["#a", "#b"] },
        ]),
      );
    });

    it("pastes the look of a part on another from the part menu", async () => {
      const red: schematic.symbol.Look = {
        key: "red",
        part: "body",
        fill: { type: "color", value: { type: "fixed", value: RED } },
      };
      const symbol = await openPainted({
        drawing: { type: "svg", markup: TWO_RECTS },
        parts: [BODY, { key: "lamp", name: "Lamp", selectors: ["#b"] }],
        looks: [red],
      });
      fireEvent.click(await findPartAction("Copy look"));
      await selectTreeItem("Lamp");
      await expectPart("Lamp");
      fireEvent.click(await findPartAction("Paste look"));
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect((await retrieveStored(symbol.key)).data.looks).toEqual([
          red,
          { ...red, key: expect.any(String), part: "lamp" },
        ]),
      );
    });

    it("makes the group around the shapes of a part the part", async () => {
      const symbol = await openPainted({
        drawing: { type: "svg", markup: GROUPED },
        parts: [{ ...BODY, selectors: ["#c", "#d"] }],
        states: [
          { type: "number", key: "tank", name: "Tank", bounds: { lower: 0, upper: 1 } },
        ],
        looks: [
          {
            key: "level",
            part: "body",
            motion: { type: "level", state: "tank", side: "bottom" },
          },
        ],
      });
      expect(screen.getByText(SHAPES_ISSUE)).toBeDefined();
      fireEvent.click(await findPartAction("Select parent group"));
      expect(await expectHeading("Group 1")).toBeDefined();
      const targets = within(await openSubmenu("Move to part"));
      fireEvent.click(targets.getByRole("menuitem", { name: "Body" }));
      await expectPart("Body");
      expect(screen.queryByText(SHAPES_ISSUE)).toBeNull();
      // The group sits in no group, so the action turns off.
      expect(disabled(await findPartAction("Select parent group"))).toBe(true);
      fireEvent.click(findButton("Save"));
      await waitFor(async () =>
        expect(await savedParts(symbol.key)).toEqual([{ ...BODY, selectors: ["#g"] }]),
      );
    });

    it("turns off Select parent group for a part in no group", async () => {
      await openPainted({ drawing: { type: "svg", markup: TWO_RECTS } });
      expect(disabled(await findPartAction("Select parent group"))).toBe(true);
    });

    it("selects the whole drawing again when the selected part is removed", async () => {
      await openEditModal(
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
          '<rect id="a" width="10" height="10"/></svg>',
      );
      fireEvent.click(
        within(getTreeItem("Part 1")).getByRole("button", { name: "Remove Part 1" }),
      );
      await waitFor(() =>
        expect(screen.queryByRole("treeitem", { name: /^Part 1/ })).toBeNull(),
      );
      expect(getTreeItem("Whole drawing").getAttribute("aria-selected")).toBe("true");
    });

    it("counts the shapes of each part in the singular and the plural", async () => {
      const grp = await createParentGroup();
      const payload = createSymbolPayload(uniqueName("counted"));
      const parts = [
        { key: "one", name: "One", selectors: ["#a"] },
        { key: "two", name: "Two", selectors: ["#a", "#b"] },
      ];
      const symbol = await client.schematics.symbols.create({
        ...payload,
        group: grp.key,
        data: { ...payload.data, drawing: { type: "svg", markup: TWO_RECTS }, parts },
      });
      await renderEditor(symbol.key, grp.key);
      await selectTreeItem("One");
      await expectPart("One");
      expect(within(getInspector()).getByText("1 shape")).toBeDefined();
      await selectTreeItem("Two");
      await expectPart("Two");
      expect(within(getInspector()).getByText("2 shapes")).toBeDefined();
    });

    it("counts each shape in a group that a part holds, and a text as one", async () => {
      await openPainted({
        drawing: {
          type: "svg",
          markup: GROUPED.replace("</g>", '<text id="t"><tspan>T</tspan></text></g>'),
        },
        parts: [{ ...BODY, selectors: ["#g"] }],
      });
      expect(within(getInspector()).getByText("3 shapes")).toBeDefined();
      expect(within(getTreeItem("Group 1", 2)).getByText("3 shapes")).toBeDefined();
    });

    it("drops the hover of a shape item that leaves the tree under the pointer", async () => {
      await openPainted({ drawing: { type: "svg", markup: TWO_RECTS } });
      const item = await waitFor(() => getTreeItem("A", 2));
      await act(async () => {
        fireEvent.mouseEnter(item);
      });
      await waitFor(() => expect(isShapeHovered(getPreviewShape("#a"))).toBe(true));
      // A click sends no mouse leave, the same as a drag that moves the item away.
      await act(async () => {
        fireEvent.click(
          within(item).getByRole("button", {
            name: "Remove A from Body",
            hidden: true,
          }),
        );
      });
      await waitFor(() => expect(isShapeHovered(getPreviewShape("#a"))).toBe(false));
    });
  });
});
