// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type enumeration, icd, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
  dispatchesTo,
  failRequests,
  spyOnSend,
} from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Portal } from "@synnaxlabs/lyra/portal";
import { pressInPage } from "@synnaxlabs/lyra/testutil";
import { Panel } from "@synnaxlabs/pluto";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { ICD } from "@/feature/icd";
import {
  client,
  createICD,
  createUsedICD,
  createWriteTask,
  ENGINE_CSV,
  failTaskLookup,
} from "@/feature/icd/testutil";
import { Task } from "@/feature/task";
import {
  createdIn,
  expectRefused,
  focusedIn,
  typeCycle,
  typeText,
} from "@/platform/icd/testutil";
import { Modals } from "@/platform/modals";
import { findLastButton } from "@/platform/modals/testutil";
import { createResourceTab, primePanel } from "@/platform/panel/testutil";
import { createActiveState } from "@/platform/project/testutil";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";
import {
  awaitTextEditing,
  commitTextEdit,
  createConsoleWrapper,
  fakePickedFile,
  getBySelector,
  interceptFilePicker,
  pickOption,
  renderSuspended,
  resolveFocusedTab,
} from "@/testutil";

const { Content } = ICD.TABS[icd.TYPE_RESOURCE_ID.type];

await Content.preload();

const renderEditor = async (
  ic: icd.ICD,
  as: Synnax = client,
  selected: icd.MessageKey[] = [],
  focused?: icd.FieldKey,
  created = false,
  usesLoaded = true,
) => {
  // A task opens from a confirm into the active project.
  const proj = await client.projects.create({ name: uniqueName("project") });
  const { wrapper, store } = await createConsoleWrapper({
    client: as,
    preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(proj) },
  });
  store.dispatch(Session.ICD.setSelected({ key: ic.key, selected, focused }));
  if (created) store.dispatch(Session.ICD.setCreated({ key: ic.key, created }));
  // Until the editor knows which tasks use the ICD, a remove or a format change asks.
  if (usesLoaded) await as.icds.retrieve({ key: ic.key, includeUses: true });
  const { panelKey, tabKey } = await createResourceTab(
    client,
    icd.resourceID(ic.key),
    ic.project,
  );
  await primePanel(wrapper, panelKey);
  const ui = (
    <Panel.Scope.Provider value={panelKey}>
      <Panel.TabScope.Provider value={tabKey}>
        <Content />
      </Panel.TabScope.Provider>
    </Panel.Scope.Provider>
  );
  // A panel hosts each tab through a portal, so a hidden tab is detached.
  const tree = (hosted: boolean) => (
    <Tree.Provider items={Task.TREE_ITEMS}>
      <Portal.Context>
        <Portal.In itemKey={tabKey}>{ui}</Portal.In>
        {hosted && <Portal.Out itemKey={tabKey} />}
      </Portal.Context>
      <Modals.Stack />
    </Tree.Provider>
  );
  const { unmount, rerender } = await renderSuspended(tree(true), { wrapper });
  // The editor is a preview until the grant check resolves, and only an editor shows
  // Import.
  if (as === client) await screen.findByRole("button", { name: "Import" });
  const reopen = async () => {
    unmount();
    await renderSuspended(tree(true), { wrapper });
  };
  const host = async (hosted: boolean) => await act(async () => rerender(tree(hosted)));
  return { store, reopen, host };
};

/**
 * Renders the editor for a client whose reads of the tasks that use an ICD fail until
 * the test finishes. Returns once a read of the uses failed. The cache retries the read
 * and reports it only after the retries, so the editor never learns the uses.
 */
const renderWithoutUses = async (ic: icd.ICD): Promise<void> => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  const c = createTestClient();
  const { failed } = failRequests(
    c,
    (target, req) =>
      target === "/icd/retrieve" &&
      icd.retrieveRequestZ.parse(req).includeUses === true,
    new Error("uses lookup failed"),
  );
  await renderEditor(ic, c, [], undefined, false, false);
  await screen.findByRole("button", { name: "Import" });
  await waitFor(() => expect(failed()).toBeGreaterThan(0));
};

const middle = (el: HTMLElement): number => {
  const { top, height } = el.getBoundingClientRect();
  return top + height / 2;
};

const cell = (column: string, row: number): HTMLInputElement =>
  screen.getByLabelText(`${column} ${row}`);

const commit = async (column: string, row: number, value: string): Promise<void> => {
  await screen.findByLabelText(`${column} ${row}`);
  const input = cell(column, row);
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

const createBinaryField = (name: string, startBit: number): icd.BinaryField => ({
  key: uuid.create(),
  name,
  startBit,
  bitLength: 8,
  byteOrder: "little_endian",
  kind: "unsigned",
  scale: 1,
  offset: 0,
  units: "",
  multiplexValues: [],
});

const createMessage = (
  fields: icd.BinaryField[],
  name: string = "Engine",
): icd.Message => ({
  key: uuid.create(),
  name,
  payload: { format: "binary", fields },
  replies: [],
});

const createJSONBase = (name: string, pointer: string) => ({
  key: uuid.create(),
  name,
  pointer,
  scale: 1,
  offset: 0,
  units: "",
});

const createJSONField = (name: string, pointer: string): icd.JSONField => ({
  ...createJSONBase(name, pointer),
  type: "float",
});

const createJSONMessage = (fields: icd.JSONField[]): icd.Message => ({
  key: uuid.create(),
  name: "Reading",
  payload: { format: "json", fields },
  replies: [],
});

const createTextMessage = (): icd.Message => ({
  key: uuid.create(),
  name: "Line",
  payload: { format: "text", delimiter: ",", prefix: "", fields: [] },
  replies: [],
});

const retrieveMessage = async (key: icd.Key): Promise<icd.Message> => {
  const [message] = (await client.icds.retrieve({ key })).messages;
  return message;
};

/** Reads the ICD through a new client, so the result is what the Core stored. */
const retrieveStored = async (key: icd.Key): Promise<icd.ICD> => {
  const core = createTestClient();
  try {
    return await core.icds.retrieve({ key });
  } finally {
    await core.close();
  }
};

const retrieveStoredMessage = async (key: icd.Key): Promise<icd.Message> =>
  (await retrieveStored(key)).messages[0];

const createFramedICD = async (framing?: icd.Framing): Promise<icd.ICD> =>
  await client.icds.create({ name: uniqueName("icd"), framing });

const retrieveStoredFraming = async (key: icd.Key): Promise<icd.Framing | undefined> =>
  (await retrieveStored(key)).framing;

const SYNC: icd.SyncFraming = {
  type: "sync",
  sync: new Uint8Array([0xaa, 0x55]),
  lengthOffset: 2,
  lengthSize: "one",
  byteOrder: "little_endian",
  lengthAdjustment: 0,
  maxLength: 65536,
};

const pick = async (select: RegExp, option: string): Promise<void> => {
  fireEvent.click(await screen.findByRole("button", { name: select }));
  fireEvent.click(await screen.findByRole("option", { name: option }));
};

const retrieveJSONField = async (key: icd.Key): Promise<icd.JSONField> => {
  const { payload } = await retrieveMessage(key);
  if (payload.format !== "json") throw new Error("expected a JSON message");
  return payload.fields[0];
};

const openOptions = async (row: number): Promise<void> => {
  fireEvent.click(await screen.findByRole("button", { name: `Options ${row}` }));
};

const retrieveNames = async (key: icd.Key): Promise<string[]> =>
  (await client.icds.retrieve({ key })).messages.map(({ name }) => name);

/** Edits the ICD through a client that the editor does not use. */
const dispatchElsewhere = async (key: icd.Key, action: icd.Action): Promise<void> => {
  const other = createTestClient();
  await other.icds.retrieve({ key });
  expect(await other.icds.dispatch(key, action)).toBe(true);
};

const findMessageItem = async (name: string): Promise<HTMLElement> => {
  const texts = await screen.findAllByText(name);
  const item = texts
    .map((t) => t.closest<HTMLElement>(`.${Menu.CONTEXT_TARGET}`))
    .find((el) => el != null);
  if (item == null) throw new Error(`no message in the list is named ${name}`);
  return item;
};

const openContextMenu = async (item: HTMLElement): Promise<void> =>
  await act(async () => {
    fireEvent.contextMenu(item);
  });

const chooseFromContextMenu = async (
  item: HTMLElement,
  label: string,
): Promise<void> => {
  await openContextMenu(item);
  fireEvent.click(await screen.findByText(label));
};

const removeFromContextMenu = async (item: HTMLElement): Promise<void> =>
  await chooseFromContextMenu(item, "Remove");

const selectAlso = (item: HTMLElement): void => {
  fireEvent.keyDown(document.body, { key: "Control", ctrlKey: true });
  fireEvent.click(item, { ctrlKey: true });
  fireEvent.keyUp(document.body, { key: "Control" });
};

const paste = (target: HTMLElement, text: string): void => {
  const clipboardData = new DataTransfer();
  clipboardData.setData("text/plain", text);
  // fireEvent.paste copies only own properties onto a new DataTransfer, which drops
  // the data set above.
  fireEvent(target, new ClipboardEvent("paste", { clipboardData, bubbles: true }));
};

/** Expects the focused input to hold value, all of it selected. */
const expectFocusedAndSelected = async (value: string): Promise<void> => {
  await waitFor(() =>
    expect((document.activeElement as HTMLInputElement | null)?.value).toBe(value),
  );
  const input = document.activeElement as HTMLInputElement;
  expect(input.selectionStart).toBe(0);
  expect(input.selectionEnd).toBe(value.length);
};

describe("ICD editor", () => {
  it("should keep the header controls on the line of the name when it needs a name", async () => {
    const { ic } = await createUsedICD();
    await renderEditor(ic);
    const name = await screen.findByLabelText("Name");
    const controls = [
      await screen.findByRole("button", { name: "Used by 1" }),
      screen.getByRole("button", { name: "Import" }),
    ];
    const offsets = (): number[] => controls.map((c) => middle(c) - middle(name));
    const before = offsets();
    before.forEach((offset) => expect(Math.abs(offset)).toBeLessThan(1));
    fireEvent.change(name, { target: { value: "" } });
    fireEvent.blur(name);
    await screen.findByText("Name is required");
    expect(offsets()).toEqual(before);
  });

  it("should add a message with a unique name, its name focused and selected", async () => {
    const ic = await createICD([createMessage([], "Message 1")]);
    await renderEditor(ic);
    await findMessageItem("Message 1");
    fireEvent.click(await screen.findByRole("button", { name: "Add message" }));
    await findMessageItem("Message 2");
    await expectFocusedAndSelected("Message 2");
    await waitFor(async () =>
      expect(await retrieveNames(ic.key)).toEqual(["Message 1", "Message 2"]),
    );
  });

  it("should leave the name of an added message unfocused when it is selected again", async () => {
    const ic = await createICD([createMessage([], "Message 1")]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: "Add message" }));
    await expectFocusedAndSelected("Message 2");
    fireEvent.click(await findMessageItem("Message 1"));
    await screen.findByDisplayValue("Message 1");
    fireEvent.click(await findMessageItem("Message 2"));
    await screen.findByDisplayValue("Message 2");
    expect((document.activeElement as HTMLInputElement | null)?.value).not.toBe(
      "Message 2",
    );
  });

  it("should add a message from the empty pane", async () => {
    const ic = await createICD([]);
    await renderEditor(ic);
    const details = getBySelector<HTMLElement>(document, ".console-panes__details");
    fireEvent.click(
      await within(details).findByRole("button", { name: "Add message" }),
    );
    await findMessageItem("Message 1");
    await expectFocusedAndSelected("Message 1");
  });

  it("should offer no add in the empty pane of a viewer", async () => {
    const ic = await createICD([]);
    await renderEditor(ic, await createTestClientWithRole(client, "Viewer"));
    const details = await waitFor(() =>
      getBySelector<HTMLElement>(document, ".console-panes__details"),
    );
    await within(details).findByText("No message selected");
    expect(within(details).queryByRole("button", { name: "Add message" })).toBeNull();
  });

  it("should focus and select the name of an ICD it just created, then clear the mark", async () => {
    const ic = await createICD([]);
    const { store } = await renderEditor(ic, client, [], undefined, true);
    await expectFocusedAndSelected(ic.name);
    await waitFor(() => expect(createdIn(store, ic.key)).toBe(false));
  });

  it("should focus the name of an ICD it just created once its hidden tab shows", async () => {
    const ic = await createICD([]);
    const { store, host } = await renderEditor(ic);
    await host(false);
    act(() => {
      store.dispatch(Session.ICD.setCreated({ key: ic.key, created: true }));
    });
    await act(async () => {});
    expect(createdIn(store, ic.key)).toBe(true);
    await host(true);
    await expectFocusedAndSelected(ic.name);
    expect(createdIn(store, ic.key)).toBe(false);
  });

  it("should leave the name of an existing ICD unfocused", async () => {
    const ic = await createICD([]);
    await renderEditor(ic);
    await screen.findByDisplayValue(ic.name);
    expect(document.activeElement).not.toBe(screen.getByDisplayValue(ic.name));
  });

  describe("at a field that a task names", () => {
    const createReading = () => {
      const flow = createJSONField("Flow", "/flow");
      return {
        flow,
        reading: createJSONMessage([createJSONField("Temp", "/temp"), flow]),
      };
    };

    it("should focus and select the name of the field", async () => {
      const { flow, reading } = createReading();
      const ic = await createICD([reading]);
      const { store } = await renderEditor(ic, client, [reading.key], flow.key);
      await waitFor(() => expect(document.activeElement).toBe(cell("Name", 2)));
      expect(cell("Name", 2).selectionStart).toBe(0);
      expect(cell("Name", 2).selectionEnd).toBe("Flow".length);
      expect(focusedIn(store, ic.key)).toBeUndefined();
    });

    it("should focus the field once its hidden tab shows", async () => {
      const { flow, reading } = createReading();
      const ic = await createICD([reading]);
      const { store, host } = await renderEditor(ic, client, [reading.key]);
      await host(false);
      const selected = [reading.key];
      act(() => {
        store.dispatch(
          Session.ICD.setSelected({ key: ic.key, selected, focused: flow.key }),
        );
      });
      await act(async () => {});
      expect(focusedIn(store, ic.key)).toBe(flow.key);
      await host(true);
      await waitFor(() => expect(document.activeElement).toBe(cell("Name", 2)));
      expect(focusedIn(store, ic.key)).toBeUndefined();
    });

    it("should not focus the field again when the editor opens again", async () => {
      const { flow, reading } = createReading();
      const ic = await createICD([reading]);
      const { reopen } = await renderEditor(ic, client, [reading.key], flow.key);
      await waitFor(() => expect(document.activeElement).toBe(cell("Name", 2)));
      await reopen();
      await screen.findByLabelText("Name 2");
      await act(async () => {});
      expect(document.activeElement).not.toBe(cell("Name", 2));
    });
  });

  it("should open at the message that the session selects", async () => {
    const b = createMessage([], "B");
    const ic = await createICD([createMessage([], "A"), b]);
    await renderEditor(ic, client, [b.key]);
    await screen.findByDisplayValue("B");
    expect(screen.queryByDisplayValue("A")).toBeNull();
  });

  it("should remove the selected messages from the context menu", async () => {
    const ic = await createICD([
      createMessage([], "A"),
      createMessage([], "B"),
      createMessage([], "C"),
    ]);
    await renderEditor(ic);
    await findMessageItem("A");
    const c = await findMessageItem("C");
    selectAlso(c);
    await removeFromContextMenu(c);
    await waitFor(() => expect(screen.queryByText("A")).toBeNull());
    expect(screen.queryByText("C")).toBeNull();
    await waitFor(async () => expect(await retrieveNames(ic.key)).toEqual(["B"]));
  });

  describe("tasks that use the ICD", () => {
    it("should count them in the header and list them on a click", async () => {
      const { ic, used } = await createUsedICD();
      await renderEditor(ic);
      const count = await screen.findByRole("button", { name: "Used by 1" });
      await act(async () => {
        fireEvent.click(count);
      });
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText(used.name);
    });

    it("should count a task that comes to use the ICD while it is open", async () => {
      const ic = await createICD([createMessage([], "A")]);
      await renderEditor(ic);
      await findMessageItem("A");
      expect(screen.queryByRole("button", { name: /^Used by/ })).toBeNull();
      await createWriteTask(ic.key, ic.messages[0].key);
      await screen.findByRole("button", { name: "Used by 1" });
    });

    it("should ask before it removes a message, and keep it on cancel", async () => {
      const { ic, used } = await createUsedICD([createMessage([], "A")]);
      await renderEditor(ic);
      const a = await findMessageItem("A");
      fireEvent.click(a);
      await removeFromContextMenu(a);
      await screen.findByText("Remove A?");
      screen.getByText(
        "A task that uses it shows an error until someone changes the task.",
      );
      await screen.findByText(used.name);
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByText("Remove A?")).toBeNull());
      expect(await retrieveNames(ic.key)).toEqual(["Command", "A"]);
    });

    it("should ask before it removes a message while the tasks cannot load", async () => {
      const ic = await createICD([createMessage([], "A"), createMessage([], "B")]);
      await renderWithoutUses(ic);
      const a = await findMessageItem("A");
      fireEvent.click(a);
      await removeFromContextMenu(a);
      await screen.findByText("Remove A?");
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByText("Remove A?")).toBeNull());
      expect(await retrieveNames(ic.key)).toEqual(["A", "B"]);
    });

    it("should ask before it changes a format while the tasks cannot load", async () => {
      const ic = await createICD([createMessage([], "A")]);
      await renderWithoutUses(ic);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      await screen.findByText("Change A to JSON?");
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByText("Change A to JSON?")).toBeNull());
      expect((await retrieveMessage(ic.key)).payload.format).toBe("binary");
    });

    it("should remove the messages once the user confirms", async () => {
      const { ic } = await createUsedICD([
        createMessage([], "A"),
        createMessage([], "B"),
      ]);
      await renderEditor(ic);
      fireEvent.click(await findMessageItem("A"));
      const b = await findMessageItem("B");
      selectAlso(b);
      await removeFromContextMenu(b);
      await screen.findByText("Remove 2 messages?");
      screen.getByText(
        "A task that uses one of them shows an error until someone changes the task.",
      );
      fireEvent.click(findLastButton("Remove"));
      await waitFor(async () =>
        expect(await retrieveNames(ic.key)).toEqual(["Command"]),
      );
    });
  });

  it("should rename a message in the list from the context menu", async () => {
    const b = createMessage([], "B");
    const ic = await createICD([createMessage([], "A"), b]);
    await renderEditor(ic);
    await chooseFromContextMenu(await findMessageItem("B"), "Rename");
    commitTextEdit(await awaitTextEditing(List.itemNameID(b.key)), "Renamed");
    await waitFor(async () =>
      expect(await retrieveNames(ic.key)).toEqual(["A", "Renamed"]),
    );
  });

  it("should offer Rename for one message, and Duplicate for several", async () => {
    const ic = await createICD([createMessage([], "A"), createMessage([], "B")]);
    await renderEditor(ic);
    await findMessageItem("A");
    const b = await findMessageItem("B");
    selectAlso(b);
    await openContextMenu(b);
    await screen.findByRole("menuitem", { name: "Duplicate" });
    expect(screen.queryByRole("menuitem", { name: "Rename" })).toBeNull();
  });

  it("should offer a viewer no item that edits the messages", async () => {
    const ic = await createICD([createMessage([], "A")]);
    await renderEditor(ic, await createTestClientWithRole(client, "Viewer"));
    await openContextMenu(await findMessageItem("A"));
    await screen.findByRole("menuitem", { name: "Reload Console" });
    for (const name of ["Rename", "Duplicate", "Remove"])
      expect(screen.queryByRole("menuitem", { name })).toBeNull();
  });

  it("should put a copy of each selected message after it and select the copies", async () => {
    const fields = [createBinaryField("Rpm", 0), createBinaryField("Temp", 8)];
    const a = createMessage(fields, "A");
    const c = createMessage([], "C");
    const ic = await createICD([a, createMessage([], "B"), c]);
    await renderEditor(ic);
    await findMessageItem("A");
    const item = await findMessageItem("C");
    selectAlso(item);
    const send = spyOnSend(client);
    await chooseFromContextMenu(item, "Duplicate");
    await waitFor(async () =>
      expect(await retrieveNames(ic.key)).toEqual(["A", "A copy", "B", "C", "C copy"]),
    );
    await waitFor(() =>
      expect(dispatchesTo(send, "/icd/dispatch", ic.key)[0]).toMatchObject({
        actions: [
          { type: "insert", insert: { path: ["messages"], after: a.key } },
          { type: "insert", insert: { path: ["messages"], after: c.key } },
        ],
      }),
    );
    const { messages } = await client.icds.retrieve({ key: ic.key });
    const [copyOfA, copyOfC] = [messages[1], messages[4]];
    expect(copyOfA.key).not.toBe(a.key);
    expect(copyOfC.key).not.toBe(c.key);
    expect(copyOfA.payload).toEqual(a.payload);
    await screen.findByDisplayValue("A copy");
  });

  it("should copy a field as the Core holds it while the field holds an edit that fails", async () => {
    const fields = [createBinaryField("Rpm", 0), createBinaryField("Temp", 8)];
    const a = createMessage(fields, "A");
    const ic = await createICD([a, createMessage([], "B")]);
    await renderEditor(ic);
    // A field needs a name, so the form holds the edit unsent.
    await commit("Name", 1, "");
    const b = await findMessageItem("B");
    selectAlso(b);
    await chooseFromContextMenu(b, "Duplicate");
    await waitFor(async () =>
      expect((await retrieveStored(ic.key)).messages.map(({ name }) => name)).toEqual([
        "A",
        "A copy",
        "B",
        "B copy",
      ]),
    );
    const { messages } = await retrieveStored(ic.key);
    expect(messages[1].payload).toEqual(a.payload);
    const [held] = (await retrieveMessage(ic.key)).payload.fields;
    expect(held.name).toBe("");
  });

  it("should show a problem on a message and its copy until their CAN IDs differ", async () => {
    const ic = await createICD([
      {
        ...createMessage([], "A"),
        payload: {
          format: "binary",
          fields: [createBinaryField("Rpm", 0)],
          identifier: {
            type: "can",
            id: 0x100,
            extended: false,
            fd: false,
            bitrateSwitched: false,
            transport: { type: "frame" },
          },
        },
      },
    ]);
    await renderEditor(ic);
    await chooseFromContextMenu(await findMessageItem("A"), "Duplicate");
    await screen.findByDisplayValue("A copy");
    const problem = (other: string): string =>
      `Message "${other}" matches the same CAN ID 0x100, so a task cannot read both ` +
      "from one source";
    await expectRefused(await screen.findByLabelText(/^ID/), "0x100", problem("A"));
    await userEvent.click(await findMessageItem("A"));
    await screen.findByDisplayValue("A");
    const id = await screen.findByLabelText<HTMLInputElement>(/^ID/);
    await expectRefused(id, "0x100", problem("A copy"));
    await typeText(/^ID/, "0x101");
    await waitFor(() => expect(id.getAttribute("aria-invalid")).toBeNull());
  });

  it("should number the copy of a message when its copy name is taken", async () => {
    const ic = await createICD([createMessage([], "A"), createMessage([], "A copy")]);
    await renderEditor(ic);
    await findMessageItem("A copy");
    await chooseFromContextMenu(await findMessageItem("A"), "Duplicate");
    await waitFor(async () =>
      expect(await retrieveNames(ic.key)).toEqual(["A", "A copy 2", "A copy"]),
    );
  });

  it("should keep field keys when a field is edited", async () => {
    const fields = [createBinaryField("Rpm", 0), createBinaryField("Temp", 8)];
    const ic = await createICD([createMessage(fields)]);
    await renderEditor(ic);
    await commit("Start bit", 2, "16");
    await waitFor(async () => {
      const { payload } = await retrieveMessage(ic.key);
      expect(payload.fields.map(({ key }) => key)).toEqual(
        fields.map(({ key }) => key),
      );
      expect(payload.fields[1]).toMatchObject({ name: "Temp", startBit: 16 });
    });
  });

  it("should keep the keys of the fields a removal leaves", async () => {
    const fields = [createBinaryField("Rpm", 0), createBinaryField("Temp", 8)];
    const ic = await createICD([createMessage(fields)]);
    await renderEditor(ic);
    await screen.findByLabelText("Name 1");
    const remove = cell("Name", 1)
      .closest("tr")
      ?.querySelector<HTMLButtonElement>("td:last-child button");
    if (remove == null) throw new Error("expected a remove button on row 1");
    fireEvent.click(remove);
    await waitFor(async () => {
      const { payload } = await retrieveMessage(ic.key);
      expect(payload.fields.map(({ key, name }) => ({ key, name }))).toEqual([
        { key: fields[1].key, name: "Temp" },
      ]);
    });
  });

  it("should clear the bitrate switch when CAN FD turns off", async () => {
    const ic = await createICD([
      {
        ...createMessage([]),
        payload: {
          format: "binary",
          fields: [createBinaryField("Rpm", 0)],
          identifier: {
            type: "can",
            id: 0x100,
            extended: false,
            fd: true,
            bitrateSwitched: true,
            transport: { type: "frame" },
          },
        },
      },
    ]);
    await renderEditor(ic);
    const brs = await screen.findByLabelText<HTMLInputElement>("Bitrate switch");
    expect(brs.checked).toBe(true);
    fireEvent.click(screen.getByLabelText("CAN FD"));
    await waitFor(() => expect(brs.checked).toBe(false));
    expect(brs.disabled).toBe(true);
    await waitFor(async () => {
      expect((await retrieveMessage(ic.key)).payload).toMatchObject({
        identifier: { fd: false, bitrateSwitched: false },
      });
    });
  });

  describe("field identifier", () => {
    const createMode = (
      kind: "integer" | "unsigned",
      bitLength: number = 8,
    ): icd.BinaryField => ({
      key: uuid.create(),
      name: "Mode",
      startBit: 0,
      bitLength,
      byteOrder: "little_endian",
      kind,
      scale: 1,
      offset: 0,
      units: "",
      multiplexValues: [],
    });

    const renderField = async (
      kind: "integer" | "unsigned",
      bitLength: number,
    ): Promise<icd.ICD> => {
      const mode = createMode(kind, bitLength);
      const ic = await createICD([
        {
          ...createMessage([]),
          payload: {
            format: "binary",
            fields: [mode],
            identifier: {
              type: "field",
              field: mode.key,
              value: { type: kind, value: "1" },
            },
          },
        },
      ]);
      await renderEditor(ic);
      return ic;
    };

    const expectStored = async (key: icd.Key, value: icd.RawValue): Promise<void> =>
      await waitFor(async () =>
        expect((await retrieveMessage(key)).payload).toMatchObject({
          identifier: { value },
        }),
      );

    it("should store a value above 2^31 in an unsigned 32-bit field", async () => {
      const ic = await renderField("unsigned", 32);
      await typeText(/^Value$/, "4294967295");
      await expectStored(ic.key, { type: "unsigned", value: "4294967295" });
      await screen.findByText("Mode = 4294967295 · 1 field");
    });

    it.each(["-128", "127"])(
      "should store %s in a signed field as a signed integer",
      async (text) => {
        const ic = await renderField("integer", 8);
        await typeText(/^Value$/, text);
        await expectStored(ic.key, { type: "integer", value: text });
      },
    );

    it("should store a value that does not fit the field and show the problem", async () => {
      const ic = await renderField("unsigned", 8);
      const value = await typeText(/^Value$/, "300");
      await expectStored(ic.key, { type: "unsigned", value: "300" });
      await expectRefused(value, "300", 'Value 300 does not fit the field "Mode"');
    });

    it("should store a value above any signed integer as unsigned in a signed field", async () => {
      const ic = await renderField("integer", 64);
      const value = await typeText(/^Value$/, "9223372036854775808");
      await expectStored(ic.key, { type: "unsigned", value: "9223372036854775808" });
      await expectRefused(
        value,
        "9223372036854775808",
        'Value 9223372036854775808 does not fit the field "Mode"',
      );
    });

    it.each(["1.5", "18446744073709551616"])(
      "should keep %s, which is not a whole number of 64 bits, with its error",
      async (text) => {
        const ic = await renderField("unsigned", 8);
        const value = await typeText(/^Value$/, text);
        await expectRefused(
          value,
          text,
          "Value must be a whole number that fits 64 bits",
        );
        await expectStored(ic.key, { type: "unsigned", value: "1" });
      },
    );

    it("should start a field identifier of a signed field at a signed zero", async () => {
      const ic = await createICD([createMessage([createMode("integer")])]);
      await renderEditor(ic);
      await pick(/^Identifier/, "Field value");
      await expectStored(ic.key, { type: "integer", value: "0" });
    });
  });

  describe("CAN identifier", () => {
    const renderCAN = async (
      extended: boolean = false,
      transport: icd.TransportType = "frame",
    ): Promise<icd.ICD> => {
      const ic = await createICD([
        {
          ...createMessage([]),
          payload: {
            format: "binary",
            fields: [createBinaryField("Rpm", 0)],
            identifier: {
              type: "can",
              id: 0x100,
              extended,
              fd: false,
              bitrateSwitched: false,
              transport: { type: transport },
            },
          },
        },
      ]);
      await renderEditor(ic);
      return ic;
    };

    const expectIDRefused = async (text: string, error: string): Promise<void> => {
      await expectRefused(await typeText(/^ID/, text), text, error);
      screen.getByText("CAN 0x100 · 1 field");
    };

    it("should keep text that is not a hex number in the ID, with its error", async () => {
      const ic = await renderCAN();
      await expectIDRefused("0x18FF5G", "ID must be a hex number, such as 0x1F0");
      expect((await retrieveMessage(ic.key)).payload).toMatchObject({
        identifier: { id: 0x100 },
      });
    });

    it.each(["0x20000000", "0x1FFFFFFFFF"])(
      "should keep %s, above any CAN ID, in the ID with its error",
      async (text) => {
        await renderCAN(true);
        await expectIDRefused(text, "A CAN ID is at most 0x1FFFFFFF");
      },
    );

    it("should store an ID above the bound of a standard frame and show it", async () => {
      const ic = await renderCAN();
      const id = await typeText(/^ID/, "0x800");
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload).toMatchObject({
          identifier: { id: 0x800 },
        }),
      );
      await expectRefused(id, "0x800", "ID 0x800 exceeds the maximum 0x7FF");
    });

    it("should clear the bound error when Extended ID turns on", async () => {
      const ic = await renderCAN();
      const id = await typeText(/^ID/, "0x800");
      await waitFor(() => expect(id.getAttribute("aria-invalid")).toBe("true"));
      fireEvent.click(screen.getByLabelText("Extended ID"));
      await waitFor(() => expect(id.getAttribute("aria-invalid")).toBeNull());
      expect((await retrieveMessage(ic.key)).payload).toMatchObject({
        identifier: { id: 0x800, extended: true },
      });
    });

    it("should save an ID typed after a refused one and clear the error", async () => {
      const ic = await renderCAN();
      const id = await typeText(/^ID/, "0x18FF5G");
      await waitFor(() => expect(id.getAttribute("aria-invalid")).toBe("true"));
      await typeText(/^ID/, "0x7FF");
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload).toMatchObject({
          identifier: { id: 0x7ff },
        }),
      );
      expect(id.getAttribute("aria-invalid")).toBeNull();
      expect(id.value).toBe("0x7FF");
    });

    it("should put back the stored ID when Esc follows refused text", async () => {
      await renderCAN();
      const id = await typeText(/^ID/, "0x18FF5G");
      await waitFor(() => expect(id.getAttribute("aria-invalid")).toBe("true"));
      await pressInPage(id, "Escape");
      await waitFor(() => expect(id.value).toBe("0x100"));
      expect(id.getAttribute("aria-invalid")).toBeNull();
    });

    it.each([
      ["J1939", "j1939"],
      ["NMEA 2000 fast packet", "fast_packet"],
    ])(
      "should store %s with an extended ID and no CAN FD, and lock both",
      async (name, type) => {
        const ic = await renderCAN();
        const fd = screen.getByLabelText<HTMLInputElement>("CAN FD");
        fireEvent.click(fd);
        await waitFor(() => expect(fd.checked).toBe(true));
        fireEvent.click(screen.getByLabelText("Bitrate switch"));
        await waitFor(async () =>
          expect((await retrieveMessage(ic.key)).payload).toMatchObject({
            identifier: { fd: true, bitrateSwitched: true },
          }),
        );
        fireEvent.click(screen.getByRole("button", { name }));
        await waitFor(async () =>
          expect((await retrieveMessage(ic.key)).payload).toMatchObject({
            identifier: {
              id: 0x100,
              extended: true,
              fd: false,
              bitrateSwitched: false,
              transport: { type },
            },
          }),
        );
        expect(screen.getByLabelText("Extended ID")).toHaveProperty("disabled", true);
        expect(fd.disabled).toBe(true);
      },
    );

    it("should unlock the frame flags when the transport is a single frame again", async () => {
      const ic = await renderCAN(true);
      fireEvent.click(screen.getByRole("button", { name: "J1939" }));
      const fd = screen.getByLabelText<HTMLInputElement>("CAN FD");
      await waitFor(() => expect(fd.disabled).toBe(true));
      fireEvent.click(screen.getByRole("button", { name: "Single frame" }));
      await waitFor(() => expect(fd.disabled).toBe(false));
      expect(screen.getByLabelText("Extended ID")).toHaveProperty("disabled", false);
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload).toMatchObject({
          identifier: { extended: true, transport: { type: "frame" } },
        }),
      );
    });

    it("should let a person fix a J1939 message that another client saved with a standard ID", async () => {
      const ic = await renderCAN(false, "j1939");
      await screen.findByText("A J1939 message needs an extended identifier");
      const extended = screen.getByLabelText<HTMLInputElement>("Extended ID");
      expect(extended.disabled).toBe(false);
      fireEvent.click(extended);
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload).toMatchObject({
          identifier: { extended: true, transport: { type: "j1939" } },
        }),
      );
      expect(extended.disabled).toBe(true);
      await waitFor(() =>
        expect(
          screen.queryByText("A J1939 message needs an extended identifier"),
        ).toBeNull(),
      );
    });

    it("should refuse a mask that is not a hex number", async () => {
      await renderCAN();
      const text = "0xZZ";
      const { left } = (await screen.findByLabelText(/^Mask/)).getBoundingClientRect();
      const mask = await typeText(/^Mask/, text);
      await expectRefused(mask, text, "Mask must be a hex number, such as 0x7F0");
      expect(mask.getBoundingClientRect().left).toBe(left);
    });
  });

  it("should keep a frame length that is not a whole number, with its error", async () => {
    await renderEditor(await createICD([createMessage([createBinaryField("Rpm", 0)])]));
    const length = await typeText(/^Length/, "1.5");
    await expectRefused(length, "1.5", "Length must be a whole number of bytes");
  });

  it("should replace the payload when the user confirms a format change", async () => {
    const ic = await createICD([createMessage([createBinaryField("Rpm", 0)])]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: "Text" }));
    fireEvent.click(await screen.findByRole("button", { name: "Change format" }));
    const delimiter = await screen.findByLabelText(/^Delimiter/);
    fireEvent.change(delimiter, { target: { value: ";" } });
    await waitFor(async () => {
      const { payload } = await retrieveMessage(ic.key);
      expect(payload).toEqual({
        format: "text",
        delimiter: ";",
        prefix: "",
        fields: [],
      });
    });
  });

  describe("format change", () => {
    const CONFIRM = "Change Engine to JSON?";

    it("should ask before it removes the field of a message, and keep it on cancel", async () => {
      const ic = await createICD([createMessage([createBinaryField("Rpm", 0)])]);
      await renderEditor(ic);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      await screen.findByText(CONFIRM);
      screen.getByText("This removes its field.");
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByText(CONFIRM)).toBeNull());
      expect((await retrieveMessage(ic.key)).payload).toMatchObject({
        format: "binary",
        fields: [{ name: "Rpm" }],
      });
    });

    it("should count the fields that it removes", async () => {
      const fields = [createBinaryField("Rpm", 0), createBinaryField("Temp", 8)];
      const ic = await createICD([createMessage(fields)]);
      await renderEditor(ic);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      await screen.findByText("This removes its 2 fields.");
    });

    it("should change the format of a message with no fields without asking", async () => {
      const ic = await createICD([createMessage([])]);
      await renderEditor(ic);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload.format).toBe("json"),
      );
      expect(screen.queryByText(CONFIRM)).toBeNull();
    });

    it("should list the tasks that use the ICD and say what they show", async () => {
      const engine = createMessage([createBinaryField("Rpm", 0)]);
      const { ic, used } = await createUsedICD([engine]);
      await renderEditor(ic, client, [engine.key]);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      await screen.findByText(`Tasks that use ${ic.name}`);
      await screen.findByText(used.name);
      screen.getByText(
        "This removes its field. A task that uses the message shows an error " +
          "until someone changes it.",
      );
    });

    it("should ask before it changes a message with no fields of an ICD that tasks use", async () => {
      const engine = createMessage([]);
      const { ic } = await createUsedICD([engine]);
      await renderEditor(ic, client, [engine.key]);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      await screen.findByText(CONFIRM);
      screen.getByText(
        "A task that uses the message shows an error until someone changes it.",
      );
      fireEvent.click(findLastButton("Change format"));
      await waitFor(async () => {
        const { messages } = await client.icds.retrieve({ key: ic.key });
        expect(messages.find(({ key }) => key === engine.key)?.payload.format).toBe(
          "json",
        );
      });
    });

    it("should open a task from it, close, and keep the format", async () => {
      const engine = createMessage([createBinaryField("Rpm", 0)]);
      const { ic, used } = await createUsedICD([engine]);
      const { store } = await renderEditor(ic, client, [engine.key]);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      fireEvent.click(await screen.findByText(used.name));
      expect(await resolveFocusedTab(store, client)).toMatchObject({
        variant: "resource",
        resource: { key: used.key },
      });
      await waitFor(() => expect(screen.queryByText(CONFIRM)).toBeNull());
      const { messages } = await client.icds.retrieve({ key: ic.key });
      expect(messages.find(({ key }) => key === engine.key)?.payload.format).toBe(
        "binary",
      );
    });

    it("should ask again for a field that another client adds while it asks", async () => {
      const rpm = createBinaryField("Rpm", 0);
      const ic = await createICD([createMessage([rpm])]);
      await renderEditor(ic);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      await screen.findByText(CONFIRM);
      const [engine] = ic.messages;
      await dispatchElsewhere(
        ic.key,
        icd.insert({
          path: ["messages", engine.key, "payload", "fields"],
          value: createBinaryField("Temp", 8),
          after: rpm.key,
        }),
      );
      await screen.findByLabelText("Name 2");
      fireEvent.click(findLastButton("Change format"));
      await screen.findByText("This removes its 2 fields.");
      expect((await retrieveMessage(ic.key)).payload.format).toBe("binary");
      fireEvent.click(findLastButton("Change format"));
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload.format).toBe("json"),
      );
    });

    it("should say this message for a blank name, and the saved name of the ICD", async () => {
      const engine = createMessage([createBinaryField("Rpm", 0)]);
      const { ic } = await createUsedICD([engine]);
      await renderEditor(ic, client, [engine.key]);
      const icdName = await screen.findByDisplayValue(ic.name);
      const messageName = screen.getByDisplayValue("Engine");
      fireEvent.change(icdName, { target: { value: "" } });
      fireEvent.blur(icdName);
      fireEvent.change(messageName, { target: { value: "" } });
      fireEvent.click(screen.getByRole("button", { name: "JSON" }));
      await screen.findByText("Change this message to JSON?");
      await screen.findByText(`Tasks that use ${ic.name}`);
    });

    it("should say why it cannot list the tasks and still change the format", async () => {
      const subject = createTestClient();
      const ic = await createICD([createMessage([createBinaryField("Rpm", 0)])]);
      await renderEditor(ic, subject);
      await screen.findByRole("button", { name: "Import" });
      failTaskLookup(subject);
      fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
      await screen.findByText("Failed to retrieve tasks: task lookup failed");
      fireEvent.click(screen.getByRole("button", { name: "Change format" }));
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload.format).toBe("json"),
      );
    });
  });

  it("should take the replies of a removed message out of the other messages", async () => {
    const reading = createMessage([], "Reading");
    const status = createMessage([], "Status");
    const query = { ...createMessage([], "Query"), replies: [reading.key, status.key] };
    const ic = await createICD([reading, status, query]);
    await renderEditor(ic);
    await removeFromContextMenu(await findMessageItem("Reading"));
    await waitFor(async () => {
      const { messages } = await client.icds.retrieve({ key: ic.key });
      expect(messages.map(({ name, replies }) => ({ name, replies }))).toEqual([
        { name: "Status", replies: [] },
        { name: "Query", replies: [status.key] },
      ]);
    });
  });

  it("should name the replies of a message from the other messages", async () => {
    const query = createMessage([], "Query");
    const reading = createMessage([], "Reading");
    const ic = await createICD([query, reading]);
    await renderEditor(ic, client, [query.key]);
    fireEvent.click(await screen.findByRole("button", { name: /^Replies/ }));
    expect(screen.queryByRole("option", { name: "Query" })).toBeNull();
    fireEvent.click(await screen.findByRole("option", { name: "Reading" }));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).replies).toEqual([reading.key]),
    );
  });

  it("should store the reply time of a message", async () => {
    const ic = await createICD([createMessage([])]);
    await renderEditor(ic);
    expect(await screen.findByLabelText<HTMLInputElement>("Reply time")).toHaveProperty(
      "placeholder",
      "100 ms",
    );
    await typeCycle("Reply time", "250");
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).replyTime).toEqual(
        TimeSpan.milliseconds(250),
      ),
    );
  });

  it.each([
    ["alone in milliseconds", "100", TimeSpan.milliseconds(100)],
    ["with a unit", "1.5s", TimeSpan.milliseconds(1500)],
  ])("should store a cycle time typed %s", async (_, text, cycleTime) => {
    const ic = await createICD([createMessage([])]);
    await renderEditor(ic);
    await typeCycle("Cycle time", text);
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).cycleTime).toEqual(cycleTime),
    );
  });

  it("should show the cycle time of a message", async () => {
    const ic = await createICD([
      { ...createMessage([]), cycleTime: TimeSpan.milliseconds(250) },
    ]);
    await renderEditor(ic);
    const cycleTime = await screen.findByLabelText<HTMLInputElement>("Cycle time");
    expect(cycleTime.value).toBe("250ms");
  });

  it("should remove the cycle time when its text is cleared", async () => {
    const ic = await createICD([
      { ...createMessage([]), cycleTime: TimeSpan.milliseconds(250) },
    ]);
    await renderEditor(ic);
    await typeCycle("Cycle time", "");
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).cycleTime).toBeUndefined(),
    );
  });

  it("should check the ICD with the Core after a cycle time is cleared", async () => {
    const ic = await createICD([
      {
        ...createMessage([createBinaryField("Rpm", 0), createBinaryField("Temp", 8)]),
        cycleTime: TimeSpan.milliseconds(250),
      },
    ]);
    await renderEditor(ic);
    const input = await screen.findByLabelText("Cycle time");
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).cycleTime).toBeUndefined(),
    );
    await commit("Scale", 2, "0");
    expect(await screen.findByText(/^Field 2: Scale must be non-zero/)).toBeTruthy();
  });

  it.each([
    ["of zero", "0", "Cycle time must be 1ns or more"],
    ["past the largest time span", "3000000h", "Cycle time is too long"],
  ])("should refuse a cycle time %s", async (_, text, error) => {
    const ic = await createICD([
      { ...createMessage([]), cycleTime: TimeSpan.milliseconds(250) },
    ]);
    await renderEditor(ic);
    const input = await screen.findByLabelText("Cycle time");
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: text } });
    expect(await screen.findByText(error)).toBeTruthy();
    fireEvent.blur(input);
    expect((await retrieveMessage(ic.key)).cycleTime).toEqual(
      TimeSpan.milliseconds(250),
    );
  });

  it("should store the pointer of a JSON field", async () => {
    const ic = await createICD([createJSONMessage([createJSONField("Temp", "/temp")])]);
    await renderEditor(ic);
    await commit("Pointer", 1, "/sensors/0/temp");
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload).toMatchObject({
        format: "json",
        fields: [{ name: "Temp", pointer: "/sensors/0/temp" }],
      }),
    );
  });

  it("should match the JSON documents whose value at a pointer equals a string", async () => {
    const ic = await createICD([createJSONMessage([createJSONField("Temp", "/temp")])]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: /^Match/ }));
    fireEvent.click(await screen.findByText("String"));
    const pointer = await screen.findByPlaceholderText("Whole document");
    fireEvent.change(pointer, { target: { value: "/kind" } });
    fireEvent.blur(pointer);
    const value = await screen.findByLabelText(/^Value/);
    fireEvent.change(value, { target: { value: "reading" } });
    fireEvent.blur(value);
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload).toMatchObject({
        match: { type: "string", pointer: "/kind", value: "reading" },
      }),
    );
  });

  it("should keep the pointer of a match when its type changes", async () => {
    const ic = await createICD([
      {
        ...createJSONMessage([]),
        payload: {
          format: "json",
          fields: [],
          match: { type: "string", pointer: "/kind", value: "reading" },
        },
      },
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: /^Match/ }));
    fireEvent.click(await screen.findByText("Signed integer"));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload).toMatchObject({
        match: { type: "integer", pointer: "/kind", value: "0" },
      }),
    );
  });

  it("should match the JSON documents that hold a value at a pointer", async () => {
    const ic = await createICD([
      {
        ...createJSONMessage([]),
        payload: {
          format: "json",
          fields: [],
          match: { type: "string", pointer: "/fault", value: "open" },
        },
      },
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: /^Match/ }));
    fireEvent.click(await screen.findByText("Present"));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload).toEqual({
        format: "json",
        fields: [],
        match: { type: "present", pointer: "/fault" },
      }),
    );
    expect(screen.getByDisplayValue("/fault")).toHaveProperty("placeholder", "");
    expect(screen.queryByLabelText(/^Value/)).toBeNull();
  });

  it("should remove the match of a message that takes any document", async () => {
    const ic = await createICD([
      {
        ...createJSONMessage([]),
        payload: {
          format: "json",
          fields: [],
          match: { type: "boolean", pointer: "/alarm", value: true },
        },
      },
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: /^Match/ }));
    fireEvent.click(await screen.findByText("Any document"));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload).toEqual({
        format: "json",
        fields: [],
      }),
    );
    expect(screen.queryByPlaceholderText("Whole document")).toBeNull();
  });

  it("should add the JSON fields a paste adds as numbers", async () => {
    const ic = await createICD([createJSONMessage([createJSONField("Temp", "/temp")])]);
    await renderEditor(ic);
    const input = await screen.findByLabelText("Name 1");
    fireEvent.focus(input);
    paste(input, "Temp\t/temp\nSpeed\t/speed");
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { name: "Temp", pointer: "/temp", type: "float" },
        { name: "Speed", pointer: "/speed", type: "float", scale: 1 },
      ]),
    );
  });

  it("should give each field a paste adds its own name", async () => {
    const ic = await createICD([createJSONMessage([createJSONField("Temp", "/temp")])]);
    await renderEditor(ic);
    const input = await screen.findByLabelText("Pointer 1");
    fireEvent.focus(input);
    paste(input, "/a\n/b\n/c");
    await waitFor(async () =>
      expect(
        (await retrieveMessage(ic.key)).payload.fields.map(({ name }) => name),
      ).toEqual(["Temp", "Field 2", "Field 3"]),
    );
  });

  it("should add a JSON field at a numbered pointer that no field reads", async () => {
    const ic = await createICD([
      createJSONMessage([
        createJSONField("Temp", "/field_3"),
        createJSONField("Raw", "/field_4/raw"),
      ]),
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { name: "Temp" },
        { name: "Raw" },
        { name: "Field 5", pointer: "/field_5" },
      ]),
    );
  });

  describe("adding a JSON field", () => {
    const addField = async (ic: icd.ICD): Promise<void> => {
      await renderEditor(ic);
      fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload.fields).toHaveLength(2),
      );
    };

    const storedPointers = async (ic: icd.ICD): Promise<string[]> =>
      (await retrieveMessage(ic.key)).payload.fields.map((f) =>
        "pointer" in f ? f.pointer : "",
      );

    it("should select the name of the added field, so typing replaces it", async () => {
      await addField(
        await createICD([createJSONMessage([createJSONField("Temp", "/temp")])]),
      );
      const name = cell("Name", 2);
      await waitFor(() => expect(document.activeElement).toBe(name));
      expect(name.value).toBe("Field 2");
      expect([name.selectionStart, name.selectionEnd]).toEqual([0, "Field 2".length]);
    });

    it("should move the pointer of the added field when it is renamed", async () => {
      const ic = await createICD([
        createJSONMessage([createJSONField("Temp", "/temp")]),
      ]);
      await addField(ic);
      await commit("Name", 2, "Inlet temp");
      await waitFor(async () =>
        expect(await storedPointers(ic)).toEqual(["/temp", "/inlet_temp"]),
      );
    });

    it("should keep the pointer of a field the message already had when it is renamed", async () => {
      const ic = await createICD([
        createJSONMessage([createJSONField("Temp", "/temp")]),
      ]);
      await addField(ic);
      await commit("Name", 1, "Outlet");
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload.fields[0].name).toBe("Outlet"),
      );
      expect(await storedPointers(ic)).toEqual(["/temp", "/field_2"]);
    });

    it("should keep the pointer of the added field once the user edits it", async () => {
      const ic = await createICD([
        createJSONMessage([createJSONField("Temp", "/temp")]),
      ]);
      await addField(ic);
      await commit("Pointer", 2, "/flow/rate");
      await commit("Name", 2, "Flow");
      await waitFor(async () =>
        expect((await retrieveMessage(ic.key)).payload.fields[1].name).toBe("Flow"),
      );
      expect(await storedPointers(ic)).toEqual(["/temp", "/flow/rate"]);
    });
  });

  it("should store the type of a binary field", async () => {
    const ic = await createICD([createMessage([createBinaryField("Temp", 0)])]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByText("Unsigned integer"));
    fireEvent.click(await screen.findByText("Signed integer"));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { name: "Temp", kind: "integer" },
      ]),
    );
  });

  it("should keep a binary default that the new type holds exactly", async () => {
    const ic = await createICD([
      createMessage([
        { ...createBinaryField("Gear", 0), kind: "unsigned", default: "200" },
      ]),
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByText("Unsigned integer"));
    fireEvent.click(await screen.findByText("Signed integer"));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { name: "Gear", kind: "integer", default: "200" },
      ]),
    );
  });

  it("should drop a binary default that the new type cannot hold", async () => {
    const ic = await createICD([
      createMessage([
        { ...createBinaryField("Gain", 0), kind: "float", bitLength: 32, default: 0.5 },
      ]),
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByText("Float"));
    fireEvent.click(await screen.findByText("Unsigned integer"));
    await waitFor(async () => {
      const [field] = (await retrieveStoredMessage(ic.key)).payload.fields;
      expect(field).toMatchObject({ name: "Gain", kind: "unsigned" });
      expect(field).not.toHaveProperty("default");
    });
  });

  it("should set the default of a binary field in its grid", async () => {
    const ic = await createICD([createMessage([createBinaryField("Odometer", 0)])]);
    await renderEditor(ic);
    await commit("Default", 1, "18446744073709551615");
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { name: "Odometer", default: "18446744073709551615" },
      ]),
    );
  });

  it("should remove a binary default when its cell is cleared", async () => {
    const ic = await createICD([
      createMessage([
        { ...createBinaryField("Gear", 0), kind: "unsigned", default: "3" },
      ]),
    ]);
    await renderEditor(ic);
    await commit("Default", 1, "");
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields[0]).not.toHaveProperty(
        "default",
      ),
    );
  });

  it("should show, set, and clear the min and max of a binary field", async () => {
    const ic = await createICD([
      createMessage([{ ...createBinaryField("Rpm", 0), min: 0, max: 100 }]),
    ]);
    await renderEditor(ic);
    expect((await screen.findByLabelText<HTMLInputElement>("Max 1")).value).toBe("100");
    await commit("Min", 1, "5");
    await commit("Max", 1, "");
    await waitFor(async () => {
      const [field] = (await retrieveStoredMessage(ic.key)).payload.fields;
      expect(field).toMatchObject({ min: 5 });
      expect(field).not.toHaveProperty("max");
    });
  });

  it("should set the min and max of a text field", async () => {
    const ic = await createICD([createTextMessage()]);
    await renderEditor(ic);
    const [addDelimited] = await screen.findAllByRole("button", { name: "Add field" });
    fireEvent.click(addDelimited);
    await commit("Min", 1, "-40");
    await commit("Max", 1, "125.5");
    await waitFor(async () =>
      expect((await retrieveStoredMessage(ic.key)).payload.fields).toMatchObject([
        { min: -40, max: 125.5 },
      ]),
    );
  });

  it("should keep and mark a min that is not a number", async () => {
    const ic = await createICD([createMessage([createBinaryField("Rpm", 0)])]);
    await renderEditor(ic);
    await commit("Min", 1, "low");
    expect(await screen.findByText("Field 1: Min is not valid")).toBeTruthy();
    expect(cell("Min", 1).value).toBe("low");
  });

  it.each([
    {
      kind: "a float",
      message: createMessage([
        { ...createBinaryField("Gain", 0), kind: "float", bitLength: 32, default: 0.5 },
      ]),
    },
    {
      kind: "an unsigned",
      message: createMessage([
        { ...createBinaryField("Gear", 0), kind: "unsigned", default: "3" },
      ]),
    },
    {
      kind: "a text",
      message: {
        key: uuid.create(),
        name: "Line",
        payload: {
          format: "text",
          delimiter: ",",
          prefix: "",
          fields: [
            {
              key: uuid.create(),
              name: "Speed",
              scale: 1,
              offset: 0,
              units: "",
              encoding: "delimited",
              position: 0,
              default: 0.5,
            },
          ],
        },
        replies: [],
      } satisfies icd.Message,
    },
  ])("should keep and mark $kind default that is not a number", async ({ message }) => {
    const ic = await createICD([message]);
    await renderEditor(ic);
    await commit("Default", 1, "fast");
    expect(await screen.findByText("Field 1: Default is not valid")).toBeTruthy();
    expect(cell("Default", 1).value).toBe("fast");
    expect((await retrieveMessage(ic.key)).payload.fields[0]).toMatchObject({
      default: "fast",
    });
  });

  it("should drop the scale when a JSON field stops being a number", async () => {
    const ic = await createICD([
      createJSONMessage([{ ...createJSONField("Time", "/ts"), scale: 0.1 }]),
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByText("Float"));
    fireEvent.click(await screen.findByText("Timestamp (ms)"));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { type: "timestamp", timeFormat: "unix_ms", scale: 1 },
      ]),
    );
  });

  it("should keep the scale when a JSON field becomes another number", async () => {
    const ic = await createICD([
      createJSONMessage([{ ...createJSONField("Count", "/n"), scale: 0.1 }]),
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByText("Float"));
    fireEvent.click(await screen.findByText("Signed integer"));
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { type: "integer", scale: 0.1 },
      ]),
    );
  });

  it("should keep the default a JSON field's new number type holds", async () => {
    const ic = await createICD([
      createJSONMessage([
        { ...createJSONBase("State", "/state"), type: "integer", default: "2" },
      ]),
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByText("Signed integer"));
    fireEvent.click(await screen.findByText("Float"));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        type: "float",
        default: 2,
      }),
    );
  });

  it("should change the type of a JSON field with a blank name", async () => {
    const ic = await createICD([createJSONMessage([createJSONField("Temp", "/temp")])]);
    await renderEditor(ic);
    await commit("Name", 1, "");
    await screen.findByText(/^Field 1: Name is required/);
    fireEvent.click(await screen.findByText("Float"));
    fireEvent.click(await screen.findByText("String"));
    await commit("Name", 1, "State");
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { name: "State", type: "string", enumValues: [] },
      ]),
    );
  });

  it("should map labels to the values of a string JSON field", async () => {
    const ic = await createICD([
      createJSONMessage([
        { ...createJSONBase("State", "/state"), type: "string", enumValues: [] },
      ]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    fireEvent.click(await screen.findByRole("button", { name: "Add mapping" }));
    await commit("Label", 1, "RUN");
    await commit("Value", 1, "running");
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        type: "string",
        enumValues: [{ label: "RUN", value: "running" }],
      }),
    );
    expect(await screen.findByText("1 mapping")).toBeTruthy();
  });

  describe("Enumeration", () => {
    /** Creates an enumeration whose entries closed and open have the values 0 and 1. */
    const createValve = async (): Promise<enumeration.Enumeration> =>
      await client.enumerations.create({
        name: uniqueName("Valve"),
        entries: [
          { key: "closed", value: 0, name: "Closed" },
          { key: "open", value: 1, name: "Open" },
        ],
      });

    /** Creates an ICD whose integer JSON field State links states, if any. */
    const createLinkedICD = async (states?: icd.States): Promise<icd.ICD> =>
      await createICD([
        createJSONMessage([
          {
            ...createJSONBase("State", "/state"),
            type: "integer",
            states,
          },
        ]),
      ]);

    const openPicker = async (): Promise<void> => {
      fireEvent.click(await screen.findByRole("button", { name: /^Enumeration/ }));
    };

    const pickEnumeration = async (name: string): Promise<void> => {
      await openPicker();
      await pickOption(name, "Search enumerations...");
    };

    it("should link a field to an enumeration and list its entries", async () => {
      const e = await createValve();
      const ic = await createLinkedICD();
      await renderEditor(ic);
      await openOptions(1);
      await pickEnumeration(e.name);
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: { enumeration: e.key, words: [] },
        }),
      );
      const lines = within(
        await screen.findByRole("list", { name: "Entries" }),
      ).getAllByRole("listitem");
      expect(lines).toHaveLength(2);
      expect(within(lines[0]).getByText("Closed")).toBeTruthy();
      expect(within(lines[0]).getByText("0")).toBeTruthy();
      expect(within(lines[1]).getByText("Open")).toBeTruthy();
      expect(within(lines[1]).getByText("1")).toBeTruthy();
      const options = screen.getByRole("button", { name: "Options 1" });
      expect(await within(options).findByText(e.name)).toBeTruthy();
    });

    it("should offer a global ICD no enumeration of a project", async () => {
      const project = await client.projects.create({ name: uniqueName("project") });
      const prefix = uniqueName("Valve");
      const [shared, owned] = await client.enumerations.create([
        { name: `${prefix}_shared`, entries: [] },
        { name: `${prefix}_owned`, entries: [], project: project.key },
      ]);
      await renderEditor(await createLinkedICD());
      await openOptions(1);
      await openPicker();
      fireEvent.change(await screen.findByPlaceholderText("Search enumerations..."), {
        target: { value: prefix },
      });
      expect(await screen.findByRole("option", { name: shared.name })).toBeTruthy();
      expect(screen.queryByRole("option", { name: owned.name })).toBeNull();
    });

    it("should offer an ICD of a project no enumeration of another project", async () => {
      const [home, other] = await client.projects.create([
        { name: uniqueName("home") },
        { name: uniqueName("other") },
      ]);
      const prefix = uniqueName("Valve");
      const [owned, foreign] = await client.enumerations.create([
        { name: `${prefix}_owned`, entries: [], project: home.key },
        { name: `${prefix}_foreign`, entries: [], project: other.key },
      ]);
      const state = { ...createJSONBase("State", "/state"), type: "integer" as const };
      const ic = await client.icds.create({
        name: uniqueName("icd"),
        messages: [createJSONMessage([state])],
        project: home.key,
      });
      await renderEditor(ic);
      await openOptions(1);
      await openPicker();
      fireEvent.change(await screen.findByPlaceholderText("Search enumerations..."), {
        target: { value: prefix },
      });
      expect(await screen.findByRole("option", { name: owned.name })).toBeTruthy();
      expect(screen.queryByRole("option", { name: foreign.name })).toBeNull();
    });

    it("should unlink a field on No enumeration", async () => {
      const e = await createValve();
      const ic = await createLinkedICD({ enumeration: e.key, words: [] });
      await renderEditor(ic);
      await openOptions(1);
      await openPicker();
      fireEvent.click(await screen.findByRole("option", { name: /No enumeration/ }));
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).not.toHaveProperty("states"),
      );
    });

    it("should link a field to an enumeration that it creates", async () => {
      const ic = await createICD([
        createJSONMessage([
          {
            ...createJSONBase(uniqueName("State"), "/state"),
            type: "unsigned",
          },
        ]),
      ]);
      const { name } = await retrieveJSONField(ic.key);
      await renderEditor(ic);
      await openOptions(1);
      await openPicker();
      fireEvent.click(
        await screen.findByRole("option", { name: "Create enumeration" }),
      );
      const input = await screen.findByLabelText<HTMLInputElement>("Enumeration name");
      expect(input.value).toBe(name);
      fireEvent.click(findLastButton("Create"));
      await waitFor(async () => {
        const f = await retrieveJSONField(ic.key);
        if (f.type !== "unsigned" || f.states == null)
          throw new Error("expected a linked unsigned field");
        expect((await client.enumerations.retrieve(f.states.enumeration)).name).toBe(
          name,
        );
      });
    });

    it("should move each word to the entry of a new enumeration with its value", async () => {
      const from = await createValve();
      const to = await client.enumerations.create({
        name: uniqueName("Gate"),
        entries: [
          { key: "shut", value: 0, name: "Shut" },
          { key: "half", value: 0.5, name: "Half" },
        ],
      });
      const ic = await createLinkedICD({
        enumeration: from.key,
        words: [
          { text: "SHUT", entry: "closed" },
          { text: "OPEN", entry: "open" },
        ],
      });
      await renderEditor(ic);
      await openOptions(1);
      await pickEnumeration(to.name);
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: { enumeration: to.key, words: [{ text: "SHUT", entry: "shut" }] },
        }),
      );
    });

    it("should add a word as the user types, and remove an entry's only word when cleared", async () => {
      const e = await createValve();
      const ic = await createLinkedICD({ enumeration: e.key, words: [] });
      await renderEditor(ic);
      await openOptions(1);
      const input = await screen.findByRole("textbox", { name: "Open word" });
      fireEvent.change(input, { target: { value: "OPEN" } });
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: { words: [{ text: "OPEN", entry: "open" }] },
        }),
      );
      expect(screen.getByRole("textbox", { name: "Open word" })).toBe(input);
      fireEvent.change(input, { target: { value: "" } });
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: { words: [] },
        }),
      );
      expect(screen.getByRole("textbox", { name: "Open word" })).toBe(input);
    });

    it("should add a second word, then focus the word that takes the place of a removed one", async () => {
      const e = await createValve();
      const ic = await createLinkedICD({
        enumeration: e.key,
        words: [{ text: "OPEN", entry: "open" }],
      });
      await renderEditor(ic);
      await openOptions(1);
      fireEvent.click(await screen.findByRole("button", { name: "Add Open word" }));
      const added = await waitFor(() => {
        const inputs = screen.getAllByRole("textbox", { name: "Open word" });
        if (inputs.length !== 2) throw new Error("expected a second Open word");
        return inputs[1];
      });
      expect(document.activeElement).toBe(added);
      fireEvent.change(added, { target: { value: "OPENED" } });
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: {
            words: [
              { text: "OPEN", entry: "open" },
              { text: "OPENED", entry: "open" },
            ],
          },
        }),
      );
      fireEvent.click(screen.getAllByRole("button", { name: "Remove Open word" })[0]);
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: { words: [{ text: "OPENED", entry: "open" }] },
        }),
      );
      const left = screen.getByRole("textbox", { name: "Open word" });
      expect(left).toHaveProperty("value", "OPENED");
      expect(document.activeElement).toBe(left);
    });

    it("should store no word until the user types in an added input", async () => {
      const e = await createValve();
      const ic = await createLinkedICD({
        enumeration: e.key,
        words: [{ text: "OPEN", entry: "open" }],
      });
      await renderEditor(ic);
      await openOptions(1);
      fireEvent.click(await screen.findByRole("button", { name: "Add Open word" }));
      fireEvent.click(screen.getByRole("button", { name: "Add Open word" }));
      const inputs = screen.getAllByRole("textbox", { name: "Open word" });
      expect(inputs).toHaveLength(2);
      expect(document.activeElement).toBe(inputs[1]);
      fireEvent.change(inputs[1], { target: { value: "OPENED" } });
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: {
            words: [
              { text: "OPEN", entry: "open" },
              { text: "OPENED", entry: "open" },
            ],
          },
        }),
      );
    });

    it("should remove a cleared word and keep its input for a new word", async () => {
      const e = await createValve();
      const ic = await createLinkedICD({
        enumeration: e.key,
        words: [
          { text: "OPEN", entry: "open" },
          { text: "OPENED", entry: "open" },
        ],
      });
      await renderEditor(ic);
      await openOptions(1);
      const [first] = await screen.findAllByRole("textbox", { name: "Open word" });
      fireEvent.change(first, { target: { value: "" } });
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: { words: [{ text: "OPENED", entry: "open" }] },
        }),
      );
      const [kept, second] = screen.getAllByRole("textbox", { name: "Open word" });
      expect(kept).toBe(first);
      expect(kept).toHaveProperty("value", "");
      expect(second).toHaveProperty("value", "OPENED");
      fireEvent.change(kept, { target: { value: "SHUT" } });
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: {
            words: [
              { text: "SHUT", entry: "open" },
              { text: "OPENED", entry: "open" },
            ],
          },
        }),
      );
    });

    it("should start the default of a field with words at the first entry with a word", async () => {
      const e = await client.enumerations.create({
        name: uniqueName("Level"),
        entries: [
          { key: "low", value: 1, name: "Low" },
          { key: "high", value: 2, name: "High" },
        ],
      });
      const ic = await createLinkedICD({
        enumeration: e.key,
        words: [{ text: "HIGH", entry: "high" }],
      });
      await renderEditor(ic);
      await openOptions(1);
      await screen.findByRole("list", { name: "Entries" });
      fireEvent.click(screen.getByRole("checkbox", { name: "Optional" }));
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({ default: "2" }),
      );
      expect(
        await screen.findByRole("button", { name: /^Default.*HIGH/ }),
      ).toBeTruthy();
    });

    it("should take the value of the entry whose word the user picks as the default", async () => {
      const e = await client.enumerations.create({
        name: uniqueName("Level"),
        entries: [
          { key: "low", value: 1, name: "Low" },
          { key: "high", value: 2, name: "High" },
        ],
      });
      // Each word spells the value of the other entry.
      const ic = await createLinkedICD({
        enumeration: e.key,
        words: [
          { text: "2", entry: "low" },
          { text: "1", entry: "high" },
        ],
      });
      await renderEditor(ic);
      await openOptions(1);
      fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
      await pick(/^Default/, "1");
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({ default: "2" }),
      );
      const options = screen.getByRole("button", { name: "Options 1" });
      expect(await within(options).findByText(`${e.name}, Default 1`)).toBeTruthy();
    });

    it("should keep a later pick when the words of an earlier one load last", async () => {
      const [from, a, b] = await Promise.all([
        createValve(),
        createValve(),
        createValve(),
      ]);
      const ic = await createLinkedICD({
        enumeration: from.key,
        words: [{ text: "OPEN", entry: "open" }],
      });
      await renderEditor(ic);
      await openOptions(1);
      await screen.findByRole("list", { name: "Entries" });
      // A slow link: the load of A waits until B is picked.
      const { promise: picked, resolve: release } = Promise.withResolvers<void>();
      const retrieve = client.enumerations.retrieve.bind(client.enumerations);
      const held = vi
        .spyOn(client.enumerations, "retrieve")
        .mockImplementation(async (params) => {
          if (params === a.key) await picked;
          return await retrieve(params);
        });
      await pickEnumeration(a.name);
      await waitFor(() => expect(held).toHaveBeenCalledWith(a.key));
      await pickEnumeration(b.name);
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          states: { enumeration: b.key, words: [{ text: "OPEN", entry: "open" }] },
        }),
      );
      release();
      await act(async () => {
        await Promise.allSettled(held.mock.results.map(({ value }) => value));
      });
      held.mockRestore();
      // A stale pick shows here at once, but reaches the Core only after a save delay.
      const options = screen.getByRole("button", { name: "Options 1" });
      expect(await within(options).findByText(b.name)).toBeTruthy();
    });

    it("should keep the enumeration and words of a field whose number kind changes", async () => {
      const e = await createValve();
      const states = { enumeration: e.key, words: [{ text: "OPEN", entry: "open" }] };
      const ic = await createLinkedICD(states);
      await renderEditor(ic);
      fireEvent.click(await screen.findByText("Signed integer"));
      fireEvent.click(await screen.findByText("Float"));
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          type: "float",
          states,
        }),
      );
    });

    it("should open the Options of a read-only field that only links an enumeration", async () => {
      const e = await createValve();
      const ic = await createLinkedICD({ enumeration: e.key, words: [] });
      await renderEditor(ic, await createTestClientWithRole(client, "Viewer"));
      await openOptions(1);
      expect(await screen.findByRole("list", { name: "Entries" })).toBeTruthy();
    });

    it("should keep the enumeration of a field that becomes a boolean, and drop it for a string", async () => {
      const e = await createValve();
      const ic = await createLinkedICD({ enumeration: e.key, words: [] });
      await renderEditor(ic);
      fireEvent.click(await screen.findByText("Signed integer"));
      fireEvent.click(await screen.findByText("Boolean"));
      await waitFor(async () =>
        expect(await retrieveJSONField(ic.key)).toMatchObject({
          type: "boolean",
          states: { enumeration: e.key },
        }),
      );
      fireEvent.click(await screen.findByText("Boolean"));
      fireEvent.click(await screen.findByText("String"));
      await waitFor(async () => {
        const f = await retrieveJSONField(ic.key);
        expect(f.type).toBe("string");
        expect(f).not.toHaveProperty("states");
      });
    });

    it("should not let a viewer change the enumeration of a field", async () => {
      const e = await createValve();
      const ic = await createLinkedICD({ enumeration: e.key, words: [] });
      await renderEditor(ic, await createTestClientWithRole(client, "Viewer"));
      await openOptions(1);
      await screen.findByRole("list", { name: "Entries" });
      await openPicker();
      await act(async () => {});
      expect(screen.queryByRole("option", { name: /No enumeration/ })).toBeNull();
    });
  });

  it("should mark an enum label that is empty", async () => {
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("State", "/state"),
          type: "string",
          enumValues: [{ label: "", value: "running" }],
        },
      ]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    const label = await screen.findByLabelText("Label 1");
    await waitFor(() => expect(label.getAttribute("aria-invalid")).toBe("true"));
  });

  it("should set and remove the default of an optional JSON field", async () => {
    const ic = await createICD([createJSONMessage([createJSONField("Temp", "/temp")])]);
    await renderEditor(ic);
    await openOptions(1);
    const dialog = await screen.findByRole("dialog", { name: "Field options" });
    fireEvent.click(await within(dialog).findByRole("checkbox", { name: "Optional" }));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({ default: 0 }),
    );
    expect(await screen.findByText("Default 0")).toBeTruthy();
    fireEvent.click(screen.getByRole("checkbox", { name: "Optional" }));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).not.toHaveProperty("default"),
    );
    const options = await screen.findByRole("button", { name: "Options 1" });
    expect(await within(options).findByText("None")).toBeTruthy();
  });

  it("should show, set, and clear the min and max of a JSON field", async () => {
    const ic = await createICD([
      createJSONMessage([{ ...createJSONField("Temp", "/temp"), min: 0, max: 100 }]),
    ]);
    await renderEditor(ic);
    expect(await screen.findByText("Min 0, Max 100")).toBeTruthy();
    await openOptions(1);
    const min = await screen.findByLabelText<HTMLInputElement>("Min");
    fireEvent.change(min, { target: { value: "5" } });
    fireEvent.blur(min);
    const max = screen.getByLabelText<HTMLInputElement>("Max");
    fireEvent.change(max, { target: { value: "" } });
    fireEvent.blur(max);
    await waitFor(async () => {
      const field = await retrieveJSONField(ic.key);
      expect(field.min).toBe(5);
      expect(field).not.toHaveProperty("max");
    });
    expect(await screen.findByText("Min 5")).toBeTruthy();
  });

  it("should store the default of an integer JSON field as text", async () => {
    const ic = await createICD([
      createJSONMessage([{ ...createJSONBase("State", "/state"), type: "unsigned" }]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
    const input = await screen.findByLabelText<HTMLInputElement>("Default");
    fireEvent.change(input, { target: { value: "18446744073709551615" } });
    fireEvent.blur(input);
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        default: "18446744073709551615",
      }),
    );
  });

  it("should set the default of a boolean JSON field", async () => {
    const ic = await createICD([
      createJSONMessage([{ ...createJSONBase("Valve", "/valve"), type: "boolean" }]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    fireEvent.click(screen.getByRole("checkbox", { name: "Optional" }));
    fireEvent.click(await screen.findByText("True"));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({ default: true }),
    );
    expect(await screen.findByText("Default True")).toBeTruthy();
  });

  it("should show and remove the default of a timestamp JSON field", async () => {
    const at = TimeStamp.milliseconds(1_700_000_000_000);
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("Time", "/time"),
          type: "timestamp",
          timeFormat: "unix_ms",
          default: { type: "constant", value: at },
        },
      ]),
    ]);
    await renderEditor(ic);
    expect(
      await screen.findByText(`Default ${at.toString("dateTime", "local")}`),
    ).toBeTruthy();
    await openOptions(1);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).not.toHaveProperty("default"),
    );
    const options = await screen.findByRole("button", { name: "Options 1" });
    expect(await within(options).findByText("None")).toBeTruthy();
  });

  it("should show the default of a timestamp JSON field that takes the time now", async () => {
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("Time", "/time"),
          type: "timestamp",
          timeFormat: "unix_ms",
          default: { type: "now" },
        },
      ]),
    ]);
    await renderEditor(ic);
    expect(await screen.findByText("Default Now")).toBeTruthy();
  });

  it("should show the default of a UUID, JSON, and bytes JSON field", async () => {
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("Device", "/device"),
          type: "uuid",
          default: { type: "random" },
        },
        { ...createJSONBase("Config", "/config"), type: "json", default: '{"a":1}' },
        { ...createJSONBase("Raw", "/raw"), type: "bytes", default: "AQI=" },
      ]),
    ]);
    await renderEditor(ic);
    expect(await screen.findByText("Default Random")).toBeTruthy();
    expect(await screen.findByText('Default {"a":1}')).toBeTruthy();
    expect(await screen.findByText('Default "AQI="')).toBeTruthy();
  });

  it("should give an optional timestamp JSON field the Unix epoch, then take the time now", async () => {
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("Time", "/time"),
          type: "timestamp",
          timeFormat: "unix_ms",
        },
      ]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
    // A read and a write can use the message, and only a constant fills a read.
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        default: { type: "constant", value: TimeStamp.ZERO },
      }),
    );
    fireEvent.click(await screen.findByText("Now"));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        default: { type: "now" },
      }),
    );
    expect(await screen.findByText("Default Now")).toBeTruthy();
  });

  it("should change the time of a constant timestamp default", async () => {
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("Time", "/time"),
          type: "timestamp",
          timeFormat: "unix_ms",
          default: {
            type: "constant",
            value: TimeStamp.milliseconds(1_700_000_000_000),
          },
        },
      ]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    fireEvent.click(await screen.findByRole("button", { name: /2023/ }));
    const input = await screen.findByPlaceholderText<HTMLInputElement>(
      "14:05, tomorrow 3pm, now - 5min",
    );
    fireEvent.change(input, { target: { value: "2026-01-02 03:04:05" } });
    expect(await screen.findByText(/local time/)).toBeTruthy();
    fireEvent.keyDown(input, { key: "Enter" });
    const at = new TimeStamp(new Date(2026, 0, 2, 3, 4, 5));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        default: { type: "constant", value: at },
      }),
    );
    expect(
      await screen.findByText(`Default ${at.toString("dateTime", "local")}`),
    ).toBeTruthy();
  });

  it("should switch a timestamp default from now to a constant", async () => {
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("Time", "/time"),
          type: "timestamp",
          timeFormat: "unix_ms",
          default: { type: "now" },
        },
      ]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    fireEvent.click(await screen.findByText("Constant"));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        default: { type: "constant" },
      }),
    );
  });

  it("should give an optional UUID JSON field the nil UUID, then a random and a constant default", async () => {
    const ic = await createICD([
      createJSONMessage([{ ...createJSONBase("Device", "/device"), type: "uuid" }]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
    expect(await screen.findByText(`Default ${uuid.ZERO}`)).toBeTruthy();
    fireEvent.click(await screen.findByText("Random"));
    expect(await screen.findByText("Default Random")).toBeTruthy();
    fireEvent.click(await screen.findByText("Constant"));
    const station = uuid.create();
    const input = await screen.findByLabelText<HTMLInputElement>("Value");
    fireEvent.change(input, { target: { value: station } });
    fireEvent.blur(input);
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        default: { type: "constant", value: station },
      }),
    );
    expect(await screen.findByText(`Default ${station}`)).toBeTruthy();
  });

  it("should keep the default of a timestamp JSON field on a time format change", async () => {
    const at = TimeStamp.milliseconds(1_700_000_000_000);
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("Time", "/time"),
          type: "timestamp",
          timeFormat: "unix_ms",
          default: { type: "constant", value: at },
        },
      ]),
    ]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByText("Timestamp (ms)"));
    fireEvent.click(await screen.findByText("Timestamp (ISO 8601)"));
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        type: "timestamp",
        timeFormat: "iso8601",
        default: { type: "constant", value: at },
      }),
    );
  });

  it("should set the default of a JSON field that holds any value", async () => {
    const ic = await createICD([
      createJSONMessage([{ ...createJSONBase("Raw", "/raw"), type: "json" }]),
    ]);
    await renderEditor(ic);
    await openOptions(1);
    fireEvent.click(await screen.findByRole("checkbox", { name: "Optional" }));
    expect(await screen.findByText("Default null")).toBeTruthy();
    const input = await screen.findByLabelText<HTMLInputElement>("Default");
    fireEvent.change(input, { target: { value: '{"mode":"auto"}' } });
    fireEvent.blur(input);
    await waitFor(async () =>
      expect(await retrieveJSONField(ic.key)).toMatchObject({
        default: '{"mode":"auto"}',
      }),
    );
  });

  it("should store an edit that leaves a problem", async () => {
    const ic = await createICD([
      createMessage([createBinaryField("Rpm", 0), createBinaryField("Temp", 8)]),
    ]);
    await renderEditor(ic);
    await commit("Scale", 2, "0");
    expect(await screen.findByText(/^Field 2: Scale must be non-zero/)).toBeTruthy();
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields[1].scale).toBe(0),
    );
  });

  it("should mark a problem shortly after an edit", async () => {
    const ic = await createICD([
      createMessage([createBinaryField("Rpm", 0), createBinaryField("Temp", 8)]),
    ]);
    await renderEditor(ic);
    await commit("Scale", 2, "0");
    expect(await screen.findByText(/^Field 2: Scale must be non-zero/)).toBeTruthy();
  });

  it("should mark a blank name shortly after an edit", async () => {
    const ic = await createICD([
      createMessage([createBinaryField("Rpm", 0), createBinaryField("Temp", 8)]),
    ]);
    await renderEditor(ic);
    await commit("Name", 2, "");
    expect(await screen.findByText(/^Field 2: Name is required/)).toBeTruthy();
  });

  it("should clear the mark when an edit fixes the problem", async () => {
    const ic = await createICD([
      createMessage([createBinaryField("Rpm", 0), createBinaryField("Temp", 8)]),
    ]);
    await renderEditor(ic);
    await commit("Scale", 2, "0");
    await screen.findByText(/^Field 2: Scale must be non-zero/);
    await commit("Scale", 2, "2");
    await waitFor(() =>
      expect(screen.queryByText(/^Field 2: Scale must be non-zero/)).toBeNull(),
    );
  });

  it("should show an edit made elsewhere", async () => {
    const rpm = createBinaryField("Rpm", 0);
    const ic = await createICD([createMessage([rpm])]);
    await renderEditor(ic);
    await screen.findByLabelText("Name 1");
    const [engine] = ic.messages;
    await dispatchElsewhere(
      ic.key,
      icd.set({
        path: ["messages", engine.key, "payload", "fields", rpm.key, "name"],
        value: "Speed",
      }),
    );
    await waitFor(() => expect(cell("Name", 1).value).toBe("Speed"));
  });

  it("should send a cell edit as an edit to its field", async () => {
    const fields = [createBinaryField("Rpm", 0), createBinaryField("Temp", 8)];
    const ic = await createICD([createMessage(fields)]);
    await renderEditor(ic);
    const [engine] = ic.messages;
    await screen.findByLabelText("Start bit 2");
    const send = spyOnSend(client);
    await commit("Start bit", 2, "16");
    await waitFor(() =>
      expect(dispatchesTo(send, "/icd/dispatch", ic.key)[0]).toMatchObject({
        actions: [
          {
            type: "set",
            set: {
              path: [
                "messages",
                engine.key,
                "payload",
                "fields",
                fields[1].key,
                "start_bit",
              ],
              value: 16,
            },
          },
        ],
      }),
    );
  });

  it("should show a viewer the ICD without the controls that edit it", async () => {
    const ic = await createICD([createMessage([createBinaryField("Mode", 0)])]);
    await renderEditor(ic, await createTestClientWithRole(client, "Viewer"));
    expect(await screen.findByText("Mode")).toBeTruthy();
    expect(screen.getByText("Binary")).toBeTruthy();
    expect(screen.queryByText("JSON")).toBeNull();
    expect(screen.queryByRole("button", { name: "Add field" })).toBeNull();
    expect(screen.queryByText("Add message")).toBeNull();
    expect(screen.queryByRole("button", { name: "Import" })).toBeNull();
  });

  it("should show a viewer the options of a JSON field without editing them", async () => {
    const ic = await createICD([
      createJSONMessage([
        {
          ...createJSONBase("State", "/state"),
          type: "string",
          enumValues: [{ label: "ON", value: "running" }],
          default: "idle",
        },
      ]),
    ]);
    await renderEditor(ic, await createTestClientWithRole(client, "Viewer"));
    await openOptions(1);
    expect(await screen.findByText("running")).toBeTruthy();
    expect(screen.getByText('Default "idle", 1 mapping')).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Add mapping" })).toBeNull();
  });

  it("should add a tagged field before it has a tag", async () => {
    const ic = await createICD([createTextMessage()]);
    await renderEditor(ic);
    const [, addTagged] = await screen.findAllByRole("button", { name: "Add field" });
    fireEvent.click(addTagged);
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { encoding: "tagged", name: "Field 1", tag: "" },
      ]),
    );
    expect(await screen.findByText(/^Field 1: Tag is required/)).toBeTruthy();
  });

  it("should set the default of a text field in its grid", async () => {
    const speed: icd.TextField = {
      key: uuid.create(),
      name: "Speed",
      scale: 1,
      offset: 0,
      units: "",
      encoding: "delimited",
      position: 0,
    };
    const ic = await createICD([
      {
        key: uuid.create(),
        name: "Line",
        payload: { format: "text", delimiter: ",", prefix: "", fields: [speed] },
        replies: [],
      },
    ]);
    await renderEditor(ic);
    await commit("Default", 1, "0.5");
    await waitFor(async () =>
      expect((await retrieveMessage(ic.key)).payload.fields).toMatchObject([
        { name: "Speed", default: 0.5 },
      ]),
    );
  });

  it("should offer a field identifier only when the message has a field", async () => {
    const ic = await createICD([createMessage([])]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: /^Identifier/ }));
    await screen.findByText("CAN");
    expect(screen.queryByText("Field value")).toBeNull();
  });

  it("should offer a field identifier when the message has a field", async () => {
    const ic = await createICD([createMessage([createBinaryField("Mode", 0)])]);
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: /^Identifier/ }));
    expect(await screen.findByText("Field value")).toBeTruthy();
  });

  it("should show the messages of an imported file", async () => {
    const picker = interceptFilePicker();
    const ic = await createICD();
    await renderEditor(ic);
    fireEvent.click(await screen.findByRole("button", { name: "Import" }));
    await waitFor(() => expect(picker.lastInput()).toBeDefined());
    picker.selectFiles([fakePickedFile("engine.csv", ENGINE_CSV)]);
    await findMessageItem("Engine");
    expect(cell("Name", 1).value).toBe("Rpm");
  });

  describe("HTTP request", () => {
    /** Creates an ICD of one JSON message that a task sends as the request. */
    const createRequestICD = async (
      http?: Partial<icd.HTTPRequest>,
    ): Promise<{ ic: icd.ICD; message: icd.Message }> => {
      const message = icd.messageZ.parse({
        name: "Poll",
        payload: { format: "json" },
        http: http == null ? undefined : icd.httpRequestZ.parse(http),
      });
      return { ic: await createICD([message]), message };
    };

    it("should store the method, path, and idempotence of the request of a message", async () => {
      const { ic, message } = await createRequestICD({ path: "/a" });
      await renderEditor(ic, client, [message.key]);
      await screen.findByText("HTTP request");
      await pick(/^Method/, "POST");
      await typeText(/^Path/, "/units/{unit}");
      fireEvent.click(screen.getByRole("checkbox", { name: "Idempotent" }));
      await waitFor(async () =>
        expect((await retrieveStored(ic.key)).messages[0].http).toEqual({
          method: "POST",
          path: "/units/{unit}",
          parameters: [],
          idempotent: true,
        }),
      );
    });

    it("should store a parameter with its name, location, and default", async () => {
      const { ic, message } = await createRequestICD({ path: "/units/{unit}" });
      await renderEditor(ic, client, [message.key]);
      fireEvent.click(await screen.findByRole("button", { name: "Add parameter" }));
      await commit("Name", 1, "unit");
      await pick(/^Location 1/, "Path");
      await commit("Default", 1, "pump");
      await waitFor(async () =>
        expect((await retrieveStored(ic.key)).messages[0].http?.parameters).toEqual([
          { key: expect.any(String), name: "unit", location: "path", default: "pump" },
        ]),
      );
      await commit("Default", 1, "");
      await waitFor(async () => {
        const [parameter] = (await retrieveStored(ic.key)).messages[0].http
          ?.parameters ?? [undefined];
        expect(parameter).toMatchObject({ name: "unit", location: "path" });
        expect(parameter?.default).toBeUndefined();
      });
    });

    it("should remove a parameter of the request", async () => {
      const unit = icd.httpParameterZ.parse({ name: "unit", location: "path" });
      const page = icd.httpParameterZ.parse({ name: "page", location: "query" });
      const { ic, message } = await createRequestICD({ parameters: [unit, page] });
      await renderEditor(ic, client, [message.key]);
      fireEvent.click(
        await screen.findByRole("button", { name: "Remove parameter 1" }),
      );
      await waitFor(async () =>
        expect((await retrieveStored(ic.key)).messages[0].http?.parameters).toEqual([
          page,
        ]),
      );
    });

    it("should show no HTTP request for a message that no endpoint sends", async () => {
      const { ic, message } = await createRequestICD();
      await renderEditor(ic, client, [message.key]);
      await screen.findByText("Message");
      expect(screen.queryByText("HTTP request")).toBeNull();
    });
  });

  describe("framing", () => {
    it.each<[string, icd.Framing]>([
      ["Delimited", { type: "delimited", delimiter: "\n" }],
      ["Fixed length", { type: "fixed", length: 1 }],
      ["Sync and length", SYNC],
      ["COBS", { type: "cobs" }],
      ["SLIP", { type: "slip" }],
    ])("should store the framing that %s picks", async (option, want) => {
      const ic = await createFramedICD();
      await renderEditor(ic);
      await pick(/^Framing/, option);
      await waitFor(async () =>
        expect(await retrieveStoredFraming(ic.key)).toEqual(want),
      );
    });

    it("should remove the framing when None is picked", async () => {
      const ic = await createFramedICD({ type: "cobs" });
      await renderEditor(ic);
      await pick(/^Framing/, "None");
      await waitFor(async () =>
        expect(await retrieveStoredFraming(ic.key)).toBeUndefined(),
      );
    });

    it("should store a delimiter written with escapes", async () => {
      const ic = await createFramedICD({ type: "delimited", delimiter: "\n" });
      await renderEditor(ic);
      const input = await typeText(/^Delimiter/, "\\r\\n");
      await waitFor(async () =>
        expect(await retrieveStoredFraming(ic.key)).toEqual({
          type: "delimited",
          delimiter: "\r\n",
        }),
      );
      expect(input.value).toBe("\\r\\n");
    });

    it("should store the length of a fixed framing", async () => {
      const ic = await createFramedICD({ type: "fixed", length: 1 });
      await renderEditor(ic);
      await typeText(/^Length/, "64");
      await waitFor(async () =>
        expect(await retrieveStoredFraming(ic.key)).toEqual({
          type: "fixed",
          length: 64,
        }),
      );
    });

    it("should store sync bytes written in hexadecimal", async () => {
      const ic = await createFramedICD(SYNC);
      await renderEditor(ic);
      const input = await typeText(/^Sync bytes/, "0x7E 0x7e01");
      await waitFor(async () =>
        expect(await retrieveStoredFraming(ic.key)).toEqual({
          ...SYNC,
          sync: new Uint8Array([0x7e, 0x7e, 0x01]),
        }),
      );
      expect(input.value).toBe("7E 7E 01");
    });

    it.each<[string, icd.Framing, RegExp, string, string]>([
      [
        "delimiter",
        { type: "delimited", delimiter: "\n" },
        /^Delimiter/,
        "\\q",
        "Delimiter must be text, with escapes such as \\n or \\x1F",
      ],
      [
        "sync bytes",
        SYNC,
        /^Sync bytes/,
        "AA 5",
        "Sync bytes must be pairs of hex digits, such as AA 55",
      ],
    ])(
      "should keep %s text that does not parse, with its error",
      async (_, framing, label, text, error) => {
        const ic = await createFramedICD(framing);
        await renderEditor(ic);
        await expectRefused(await typeText(label, text), text, error);
        expect(await retrieveStoredFraming(ic.key)).toEqual(framing);
      },
    );

    it("should set and remove the checksum of a sync framing", async () => {
      const ic = await createFramedICD(SYNC);
      await renderEditor(ic);
      await pick(/^Checksum/, "CRC-32");
      await waitFor(async () =>
        expect(await retrieveStoredFraming(ic.key)).toEqual({
          ...SYNC,
          checksum: { algorithm: "crc32", byteOrder: "little_endian" },
        }),
      );
      await pick(/^Checksum/, "None");
      await waitFor(async () =>
        expect(await retrieveStoredFraming(ic.key)).toEqual(SYNC),
      );
    });
  });
});
