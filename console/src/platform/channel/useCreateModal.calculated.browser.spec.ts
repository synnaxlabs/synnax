// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type group, type project } from "@synnaxlabs/client";
import { createChannelGroup, createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { Channel } from "@/platform/channel";
import { getExpressionEditorURI } from "@/platform/channel/testutil";
import {
  findButton,
  getSwitch,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { createActiveState } from "@/platform/project/testutil";
import {
  CaptureStatuses,
  findDialogTriggerByText,
  getBySelector,
  getInputItem,
  MONACO_TIMEOUT,
  resizePage,
} from "@/testutil";

const client = createTestClient();

/** @returns the expression of the calculation that writes the channel. */
const expressionOf = async (name: string): Promise<string> => {
  const { payload } = await client.channels.retrieve(name);
  if (payload.calculation == null) throw new Error("the channel has no calculation");
  return (await client.calculations.retrieve({ key: payload.calculation })).expression;
};

interface OpenModalOptions {
  analytics?: Analytics.Sink;
  /** Receives the status notifications on each change. */
  onStatuses?: (statuses: Status.NotificationSpec[]) => void;
  /** The open project, or none when absent. */
  open?: project.Project;
}

const openModal = async (
  params?: Channel.CreateParams,
  { analytics, onStatuses, open }: OpenModalOptions = {},
): Promise<ModalOpenerHandle<void>> => {
  const handle = await renderModalOpener(
    Channel.useCreateModal,
    [{ kind: "calculated", ...params }],
    {
      client,
      analytics,
      preloadedState: open == null ? undefined : { project: createActiveState(open) },
      extra:
        onStatuses == null ? undefined : createElement(CaptureStatuses, { onStatuses }),
    },
  );
  await screen.findByPlaceholderText("Channel name");
  // The expression editor suspends until Monaco loads, and Monaco draws its text layer
  // after the editor mounts. A suspension during the synchronous act of a later
  // fireEvent fails the test.
  await waitFor(
    () => expect(document.querySelector(".pluto-editor .view-lines")).not.toBeNull(),
    { timeout: MONACO_TIMEOUT },
  );
  return handle;
};

// Create more clears the name before Monaco clears the expression, so a spec that
// types again waits for both.
const expectCleared = (): void => {
  expect(nameInput().value).toBe("");
  expect(expressionText()).toBe("");
};

/** @returns the text layer of the open expression editor. */
const editor = (): HTMLElement => {
  const el = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
  if (el == null) throw new Error("expression editor not found");
  return el;
};

/** @returns the text of the open expression editor. Monaco draws no-break spaces. */
const expressionText = (): string => editor().textContent.replaceAll("\u00a0", " ");

const nameInput = (): HTMLInputElement =>
  screen.getByPlaceholderText<HTMLInputElement>("Channel name");

const typeName = (value: string): void => {
  fireEvent.change(nameInput(), { target: { value } });
};

const typeExpression = async (text: string): Promise<void> => {
  await userEvent.click(editor());
  await userEvent.keyboard(text);
};

const pressCreate = async (): Promise<void> => {
  await act(async () => {
    fireEvent.click(findButton("Create"));
  });
};

describe("useCreateModal calculated", { timeout: MONACO_TIMEOUT }, () => {
  it.each([
    [1280, 800],
    [900, 700],
    [480, 800],
  ])("should show every field with no scroll at %i x %i", async (width, height) => {
    await resizePage(width, height);
    await openModal();
    const body = getBySelector(document, ".lyra-modal__body");
    expect(body.scrollHeight).toBe(body.clientHeight);
    expect(body.scrollWidth).toBe(body.clientWidth);
  });

  describe("kind", () => {
    const KINDS = ["Data", "Virtual", "Calculated"];

    const selectKind = async (name: string): Promise<void> => {
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name }));
      });
      await waitFor(() => expect(getKind()).toEqual([name]));
    };

    const getKind = (): string[] =>
      KINDS.filter(
        (name) =>
          screen.getByRole("button", { name }).getAttribute("aria-pressed") === "true",
      );

    it("should open as a calculated channel", async () => {
      await openModal();
      expect(getKind()).toEqual(["Calculated"]);
    });

    it("should keep the name, the folder, and the description in each kind", async () => {
      const folder = await createChannelGroup(client);
      await openModal({ group: folder.key });
      typeName("tank_dp");
      fireEvent.change(screen.getByRole("textbox", { name: "Description" }), {
        target: { value: "Across the filter" },
      });
      for (const name of [...KINDS, ...KINDS]) {
        await selectKind(name);
        expect(nameInput().value).toBe("tank_dp");
        expect(screen.getByDisplayValue("Across the filter")).toBeTruthy();
        expect(await screen.findByText(folder.name)).toBeTruthy();
      }
    });

    it("should keep the other fields mounted when the kind changes", async () => {
      await openModal();
      const fields = [
        nameInput(),
        screen.getByRole("textbox", { name: "Description" }),
      ];
      for (const name of KINDS) {
        await selectKind(name);
        for (const field of fields) expect(field.isConnected).toBe(true);
      }
    });

    it("should keep the expression while another kind is picked", async () => {
      await openModal();
      await typeExpression("return 42");
      await selectKind("Data");
      expect(document.querySelector(".pluto-editor")).toBeNull();
      await selectKind("Calculated");
      await waitFor(() => expect(expressionText()).toBe("return 42"), {
        timeout: MONACO_TIMEOUT,
      });
    });

    it("should show no error when the kind of an empty dialog changes", async () => {
      await openModal();
      for (const name of KINDS) {
        await selectKind(name);
        expect(screen.queryByText("Name is required")).toBeNull();
      }
    });

    it("should give each line its full height in a dialog that is still growing", async () => {
      await openModal();
      const lines = ["Expression", "Operation"].map((label) => getInputItem(label));
      const heights = lines.map((line) => line.offsetHeight);
      const body = document.querySelector<HTMLElement>(".lyra-modal__body");
      assertDefined(body);
      body.style.height = "200px";
      body.style.flex = "none";
      expect(lines.map((line) => line.offsetHeight)).toEqual(heights);
    });

    it("should open at one place for every kind", async () => {
      await resizePage(1280, 800);
      const tops: string[] = [];
      for (const kind of ["data", "calculated"] as const) {
        await renderModalOpener(Channel.useCreateModal, [{ kind }], { client });
        await screen.findByPlaceholderText("Channel name");
        tops.push(getComputedStyle(getBySelector(document, ".lyra-modal")).top);
        cleanup();
      }
      expect(tops[1]).toBe(tops[0]);
    });

    it("should give the editor the height of its line", async () => {
      await openModal();
      const box = editor().closest<HTMLElement>(".pluto-editor");
      assertDefined(box);
      expect(box.offsetHeight).toBeGreaterThan(
        getInputItem("Expression").offsetHeight / 2,
      );
    });
  });

  describe("operation selection", () => {
    it("should hide the window and reset-channel fields for the none operation", async () => {
      await openModal();
      await waitFor(() => expect(screen.getByText("Derivative")).toBeTruthy());
      expect(screen.queryByText("Window")).toBeNull();
      expect(screen.queryByText("Reset channel")).toBeNull();
    });

    it("should show the window and reset-channel fields for a windowed operation only", async () => {
      await openModal();
      fireEvent.click(await screen.findByText("Average"));
      await waitFor(() => expect(screen.getByText("Window")).toBeTruthy());
      expect(screen.getByText("Reset channel")).toBeTruthy();
      fireEvent.click(screen.getByText("Derivative"));
      await waitFor(() => expect(screen.queryByText("Window")).toBeNull());
      expect(screen.queryByText("Reset channel")).toBeNull();
    });
  });

  describe("reset channel picker", () => {
    it("should list boolean channels and exclude other data types", async () => {
      const base = uniqueName("reset");
      await client.channels.create({
        name: `${base}_bool`,
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      await client.channels.create({
        name: `${base}_u8`,
        dataType: DataType.UINT8,
        virtual: true,
      });
      await openModal();
      await waitFor(() => expect(screen.getByText("Average")).toBeTruthy());
      fireEvent.click(screen.getByText("Average"));
      await waitFor(() => expect(screen.getByText("Reset channel")).toBeTruthy());
      fireEvent.click(screen.getByText("Select channel"));
      fireEvent.change(await screen.findByPlaceholderText("Search channels..."), {
        target: { value: base },
      });
      await screen.findByText(`${base}_bool`);
      expect(screen.queryByText(`${base}_u8`)).toBeNull();
    });
  });

  describe("primary input", () => {
    it("should name no primary input for a new channel, and say Auto once", async () => {
      await openModal();
      const trigger = await findDialogTriggerByText("Auto");
      expect(getInputItem("Primary input").contains(trigger)).toBe(true);
      expect(within(trigger).getAllByText(/Auto/)).toHaveLength(1);
    });

    it("should say that a new expression reads no channels", async () => {
      await openModal();
      fireEvent.click(await findDialogTriggerByText("Auto"));
      expect(await screen.findByText("The expression reads no channels")).toBeDefined();
      expect(screen.queryByText("Did not retrieve channels")).toBeNull();
    });
  });

  describe("validation", () => {
    it("should keep the modal open and show errors when the name and expression are empty", async () => {
      await openModal();
      await expect
        .poll(() => findButton("Create").className.includes("disabled"))
        .toBe(false);
      fireEvent.click(findButton("Create"));
      await expect.poll(() => screen.queryByText("Name is required")).toBeTruthy();
      expect(
        screen.getByText("Expression must contain a return statement"),
      ).toBeTruthy();
      expect(screen.getByPlaceholderText("Channel name")).toBeTruthy();
    });
  });

  describe("an expression that the Core refuses", () => {
    it("should show a short error at the expression and no toast", async () => {
      let statuses: Status.NotificationSpec[] = [];
      await openModal({}, { onStatuses: (next) => (statuses = next) });
      const name = uniqueName("calc_refused");
      typeName(name);
      const missing = uniqueName("missing");
      await typeExpression(`return ${missing} * 2`);
      fireEvent.click(findButton("Create"));
      expect(
        await screen.findByText(new RegExp(`^Undefined symbol: ${missing}`)),
      ).toBeTruthy();
      expect(statuses.filter(({ variant }) => variant === "error")).toEqual([]);
      expect(screen.queryByText("Failed to create calculated channel")).toBeNull();
      expect(await client.channels.retrieve({ where: { name: { eq: name } } })).toEqual(
        [],
      );
    });
  });

  describe("layout", () => {
    /** @returns the space between the lowest of the elements and the item below. */
    const gapBetween = (above: NodeListOf<Element>, item: string): number =>
      getInputItem(item).getBoundingClientRect().top -
      Math.max(...Array.from(above, (el) => el.getBoundingClientRect().bottom));

    const pickMin = async (): Promise<void> => {
      fireEvent.click(screen.getByText("Min"));
      await screen.findByText("Reset channel");
    };

    const open = async (width: number): Promise<void> => {
      await resizePage(width, 810);
      await openModal();
    };

    it.each([1080, 600])(
      "should keep one gap above the primary input with and without help text at %i px",
      async (width) => {
        await open(width);
        const row = getBySelector(document, ".console-operations");
        const gap = gapBetween(
          row.querySelectorAll(".lyra-select-btns"),
          "Primary input",
        );
        expect(gap).toBeGreaterThan(0);
        await pickMin();
        expect(
          gapBetween(row.querySelectorAll(".lyra-input-help-text"), "Primary input"),
        ).toBeCloseTo(gap, 0);
      },
    );

    it.each([1080, 600])(
      "should hold the operation buttons still at %i px",
      async (width) => {
        await open(width);
        const top = (): number => screen.getByText("Min").getBoundingClientRect().top;
        const initial = top();
        await pickMin();
        expect(top()).toBe(initial);
        fireEvent.click(screen.getByText("Derivative"));
        await waitFor(() => expect(screen.queryByText("Reset channel")).toBeNull());
        expect(top()).toBe(initial);
      },
    );

    it("should show every field of a windowed operation with no scroll at 1080 px", async () => {
      await open(1080);
      await pickMin();
      const body = getBySelector(document, ".lyra-modal__body");
      expect(body.scrollHeight).toBe(body.clientHeight);
    });
  });

  describe("create more", () => {
    it("should clear the form and focus the name for the next channel", async () => {
      await openModal();
      const name = uniqueName("calc_more");
      typeName(name);
      await typeExpression("return 1");
      fireEvent.click(getSwitch("Create more"));
      await pressCreate();
      await waitFor(async () => {
        expect(await expressionOf(name)).toBe("return 1");
      });
      await waitFor(() => expectCleared());
      await waitFor(() => expect(document.activeElement).toBe(nameInput()));
    });
  });

  describe("expression document", () => {
    it("should open the expression of a new channel at no resource", async () => {
      await openModal();
      await waitFor(() =>
        expect(getExpressionEditorURI()).toMatch(/^arc:\/\/block\/[^/#]+#/),
      );
    });

    it("should open the expression of a new channel at its folder, and keep the text when the folder changes", async () => {
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      await openModal({ group: folder.key });
      await waitFor(() =>
        expect(getExpressionEditorURI()).toMatch(
          new RegExp(`^arc://block/group:${folder.key}/[^/#]+#`),
        ),
      );
      await typeExpression("return 1");
      fireEvent.click(await screen.findByText(folder.name));
      fireEvent.click(await screen.findByText("No folder"));
      await waitFor(() =>
        expect(getExpressionEditorURI()).toMatch(/^arc:\/\/block\/[^/#]+#/),
      );
      await waitFor(() => expect(expressionText()).toBe("return 1"));
    });
  });

  it("should close and report a new calculated channel once it is created", async () => {
    const analytics = createTestSink();
    await openModal({}, { analytics });
    const name = uniqueName("calc");
    typeName(name);
    await typeExpression("return 1");
    expect(analytics.capture).not.toHaveBeenCalled();
    await pressCreate();
    await waitFor(() =>
      expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
    );
    expect(await expressionOf(name)).toBe("return 1");
    expect(analytics.capture).toHaveBeenCalledExactlyOnceWith("channel_created", {
      calculated: true,
    });
  });

  describe("projects", () => {
    const createOpen = async (): Promise<project.Project> =>
      await client.projects.create({ name: uniqueName("open") });

    const create = async (name: string): Promise<channel.Channel> => {
      typeName(name);
      await typeExpression("return 1");
      await pressCreate();
      return await waitFor(async () => {
        const [ch] = await client.channels.retrieve({ where: { name: { eq: name } } });
        if (ch == null) throw new Error("the channel does not exist yet");
        return ch;
      });
    };

    it("should open the expression at the open project and create the channel at the top of it", async () => {
      const open = await createOpen();
      await openModal({}, { open });
      await waitFor(() =>
        expect(getExpressionEditorURI()).toMatch(
          new RegExp(`^arc://block/project:${open.key}/[^/#]+#`),
        ),
      );
      const ch = await create(uniqueName("calc_open"));
      expect(ch.project).toBe(open.key);
      expect(ch.group).toBeUndefined();
    });

    it("should create a Global channel in a Global folder while a project is open", async () => {
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      await openModal({ group: folder.key }, { open: await createOpen() });
      const ch = await create(uniqueName("calc_global"));
      expect(ch.group).toBe(folder.key);
      expect(ch.project).toBeUndefined();
    });
  });

  describe("folders", () => {
    const createFolder = async (): Promise<group.Group> =>
      await client.groups.create({ name: uniqueName("folder"), scope: "channel" });

    const fill = async (name: string): Promise<void> => {
      typeName(name);
      await typeExpression("return 1");
    };

    /** @returns the folder of the channel of the name, wherever the channel is. */
    const folderOf = async (name: string): Promise<group.Key | undefined> => {
      const [ch] = await client.channels.retrieve({ where: { name: { eq: name } } });
      return ch.group;
    };

    it("should create the channel in the folder that opens the modal, with its description", async () => {
      const folder = await createFolder();
      await openModal({ group: folder.key });
      expect(await screen.findByText(folder.name)).toBeTruthy();
      const name = uniqueName("calc_folder");
      await fill(name);
      fireEvent.change(screen.getByRole("textbox", { name: "Description" }), {
        target: { value: "  Twice the source\n" },
      });
      await pressCreate();
      await waitFor(async () => {
        const [ch] = await client.channels.retrieve({ where: { name: { eq: name } } });
        expect(ch.group).toEqual(folder.key);
        expect(ch.description).toBe("Twice the source");
      });
    });

    it("should put each field one field gap below the field above it", async () => {
      await openModal({ group: (await createFolder()).key });
      const folder = getInputItem("Folder").getBoundingClientRect();
      const expression = getInputItem("Expression").getBoundingClientRect();
      const operation = getInputItem("Operation").getBoundingClientRect();
      // A field's help text fills the gap below it, so each field ends where the next
      // one starts.
      expect(expression.top).toBeCloseTo(folder.bottom, 0);
      expect(operation.top).toBeCloseTo(expression.bottom, 0);
    });

    it("should keep the folder for the next channel when create more is enabled", async () => {
      const folder = await createFolder();
      await openModal({ group: folder.key });
      fireEvent.click(getSwitch("Create more"));
      const first = uniqueName("calc_folder");
      await fill(first);
      await pressCreate();
      await waitFor(async () => expect(await folderOf(first)).toEqual(folder.key));
      await waitFor(() => expectCleared());
      const second = uniqueName("calc_folder");
      await fill(second);
      await pressCreate();
      await waitFor(async () => expect(await folderOf(second)).toEqual(folder.key));
    });
  });
});
