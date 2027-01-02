// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, opcua, scale, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { Telem } from "@synnaxlabs/lyra/telem";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Scale } from "@/feature/scale";
import { Modals } from "@/platform/modals";
import { createScale as createUnowned } from "@/platform/scale/testutil";
import { Tree } from "@/platform/tree";
import {
  awaitGranted,
  awaitTextEditingElement,
  clickAndSettle,
  commitTextEdit,
  createConsoleWrapper,
  openContextMenu,
  searchList,
} from "@/testutil";

const client = createTestClient();

const createScale = async (
  overrides: Partial<scale.New> = {},
): Promise<scale.Scale> => {
  const s = await createUnowned(client, overrides);
  onTestFinished(async () => await client.scales.delete(s.key));
  return s;
};

/** Creates a task with an input that reads through the scale. */
const createUser = async (s: scale.Scale): Promise<string> => {
  const name = uniqueName("task");
  const { key } = await client.tasks.create({
    name,
    type: "opc_read",
    config: opcua.readConfigZ.parse({
      channels: [{ key: "a", nodeName: "A", nodeId: "NS=2;I=1", scale: s.key }],
    }),
  });
  onTestFinished(async () => await client.tasks.delete(key));
  return name;
};

const renderScales = async (
  as: Synnax = client,
  props: Scale.SettingsProps = {},
): Promise<void> => {
  const { wrapper: Console } = await createConsoleWrapper({ client: as });
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Tree.Provider items={{}}>
        {children}
        <Modals.Stack />
      </Tree.Provider>
    </Console>
  );
  await act(async () => {
    render(<Scale.Settings {...props} />, { wrapper });
  });
};

// The Core holds scales from other tests, so each test searches until only its own
// scales are listed.
const search = async (term: string, count = 1, as: Synnax = client): Promise<void> =>
  await searchList(as, "Search scales", term, count);

const line = (name: string): HTMLElement => screen.getByRole("option", { name });

const deleted = async (key: scale.Key): Promise<boolean> => {
  try {
    await client.scales.retrieve(key);
    return false;
  } catch (e) {
    return NotFoundError.matches(e);
  }
};

describe("Scale.Settings", () => {
  it("should create a scale from Create scale and open its fields", async () => {
    await renderScales();
    await clickAndSettle("Create scale");
    const name = uniqueName("scale");
    onTestFinished(async () => {
      const made = await client.scales.retrieve({ name: [name] });
      await client.scales.delete(made.map((s) => s.key));
    });
    fireEvent.change(await screen.findByLabelText("Scale name"), {
      target: { value: name },
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
    });
    const fields = await screen.findByRole("region", { name: `${name} fields` });
    expect(await within(fields).findByText("Scale by")).toBeTruthy();
    await expect
      .poll(async () => (await client.scales.retrieve({ name: [name] })).length)
      .toBe(1);
  });

  it("should create one scale when the user saves again during a save", async () => {
    await renderScales();
    await clickAndSettle("Create scale");
    const name = uniqueName("scale");
    onTestFinished(async () => {
      const names = [name, `${name} (1)`];
      const made = await client.scales.retrieve({ name: names });
      await client.scales.delete(made.map((s) => s.key));
    });
    const send = vi.spyOn(client.scales, "create");
    onTestFinished(() => send.mockRestore());
    const field = await screen.findByLabelText("Scale name");
    fireEvent.change(field, { target: { value: name } });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
      // The form joins a second save to one that has not started, so let it start.
      await Promise.resolve();
      await Promise.resolve();
      fireEvent.keyDown(field, { key: "Enter" });
    });
    await screen.findByRole("region", { name: `${name} fields` });
    expect(send).toHaveBeenCalledOnce();
  });

  it("should say under the name field that a scale needs a name", async () => {
    await renderScales();
    await clickAndSettle("Create scale");
    const field = await screen.findByLabelText("Scale name");
    const controls = [
      field,
      screen.getByRole("button", { name: "Create" }),
      screen.getByRole("button", { name: "Cancel" }),
    ];
    const tops = (): number[] => controls.map((c) => c.getBoundingClientRect().top);
    const before = tops();
    fireEvent.change(field, { target: { value: "  " } });
    fireEvent.click(controls[1]);
    const help = await screen.findByText("Name is required");
    expect(field.getAttribute("aria-describedby")).toBe(help.id);
    expect(tops()).toEqual(before);
    fireEvent.change(field, { target: { value: "PT-1" } });
    expect(screen.queryByText("Name is required")).toBeNull();
  });

  it("should show the units and the serial number of a scale", async () => {
    const s = await createScale({ serialNumber: uniqueName("sn") });
    await renderScales();
    await search(s.name);
    expect(line(s.name).textContent).toContain("V → psi");
    expect(line(s.name).textContent).toContain(s.serialNumber);
    expect(within(line(s.name)).queryByTitle(/^No (units|serial number)$/)).toBeNull();
  });

  it("should show a hyphen for each detail that a scale does not have", async () => {
    const bare = await createScale({ rawUnit: "", scaledUnit: "" });
    await renderScales();
    await search(bare.name);
    const cells = within(line(bare.name));
    ["No units", "No serial number", "No due date"].forEach((title) =>
      expect(cells.getByTitle(title).textContent).toBe("-"),
    );
  });

  it("should show a hyphen for a detail that holds only spaces", async () => {
    const blank = await createScale({
      rawUnit: " ",
      scaledUnit: " ",
      serialNumber: " ",
    });
    await renderScales();
    await search(blank.name);
    const cells = within(line(blank.name));
    ["No units", "No serial number"].forEach((title) =>
      expect(cells.getByTitle(title).textContent).toBe("-"),
    );
  });

  it("should leave out a unit that holds only spaces", async () => {
    const s = await createScale({ rawUnit: " ", scaledUnit: "psi" });
    await renderScales();
    await search(s.name);
    const cells = within(line(s.name));
    expect(cells.getByText("psi").textContent).toBe("psi");
    expect(cells.queryByTitle("No units")).toBeNull();
  });

  it("should find a scale by its serial number", async () => {
    const s = await createScale({ serialNumber: uniqueName("sn") });
    await renderScales();
    await search(s.serialNumber ?? "");
    expect(line(s.name)).toBeTruthy();
  });

  it("should mark only a calibration that is past due", async () => {
    const prefix = uniqueName("due");
    const today = Telem.Text.toUTCDay(TimeStamp.now());
    await createScale({ name: `${prefix}-past`, due: today.sub(TimeSpan.days(3)) });
    await createScale({ name: `${prefix}-later`, due: today.add(TimeSpan.days(3)) });
    await createScale({ name: `${prefix}-none` });
    await renderScales();
    await search(prefix, 3);
    expect(line(`${prefix}-past`).textContent).toContain("Overdue");
    expect(line(`${prefix}-later`).textContent).not.toContain("Overdue");
    expect(line(`${prefix}-none`).textContent).not.toContain("Overdue");
  });

  it("should show the fields on a click and hide them on the next one", async () => {
    const s = await createScale();
    await renderScales();
    await search(s.name);
    fireEvent.click(line(s.name));
    const name = `${s.name} fields`;
    expect(await screen.findByRole("region", { name })).toBeTruthy();
    fireEvent.click(line(s.name));
    await waitFor(() => expect(screen.queryByRole("region", { name })).toBeNull());
  });

  it("should show and hide the fields with the arrow keys", async () => {
    const s = await createScale();
    await renderScales();
    await search(s.name);
    const name = `${s.name} fields`;
    fireEvent.keyDown(line(s.name), { key: "ArrowRight" });
    expect(await screen.findByRole("region", { name })).toBeTruthy();
    fireEvent.keyDown(line(s.name), { key: "ArrowLeft" });
    await waitFor(() => expect(screen.queryByRole("region", { name })).toBeNull());
  });

  it("should save an edit to the fields of a scale", async () => {
    const s = await createScale();
    await renderScales();
    await search(s.name);
    fireEvent.click(line(s.name));
    const field = await screen.findByLabelText("Serial number");
    fireEvent.change(field, { target: { value: "88213" } });
    fireEvent.blur(field);
    await expect
      .poll(async () => (await client.scales.retrieve(s.key)).serialNumber)
      .toBe("88213");
  });

  it("should rename a scale from its menu", async () => {
    const s = await createScale();
    await renderScales();
    await search(s.name);
    await openContextMenu(s.name);
    await clickAndSettle("Rename");
    const name = uniqueName("renamed");
    commitTextEdit(await awaitTextEditingElement(), name);
    await expect
      .poll(async () => (await client.scales.retrieve(s.key)).name)
      .toBe(name);
  });

  it("should delete every selected scale at once after confirming", async () => {
    const prefix = uniqueName("bulk");
    const a = await createScale({ name: `${prefix}-a` });
    const b = await createScale({ name: `${prefix}-b` });
    await renderScales();
    await search(prefix, 2);
    screen
      .getAllByRole("checkbox", { name: "Select" })
      .forEach((box) => fireEvent.click(box));
    await openContextMenu(a.name);
    expect(screen.queryByText("Rename")).toBeNull();
    await clickAndSettle("Delete");
    const confirm = await screen.findByRole("button", { name: "Delete" });
    await waitFor(() => expect(confirm.getAttribute("aria-disabled")).toBeNull());
    await act(async () => {
      fireEvent.click(confirm);
    });
    await expect.poll(async () => await deleted(a.key)).toBe(true);
    await expect.poll(async () => await deleted(b.key)).toBe(true);
  });

  it("should name the tasks that use a scale and refuse to delete it", async () => {
    const s = await createScale();
    const task = await createUser(s);
    await renderScales();
    await search(s.name);
    const used = await within(line(s.name)).findByRole("button", { name: "Used by 1" });
    await act(async () => fireEvent.click(used));
    expect(await screen.findByText(task)).toBeTruthy();
    await act(async () => fireEvent.click(used));
    await openContextMenu(s.name);
    await clickAndSettle("Delete");
    expect(await screen.findByText(`${s.name} is in use`)).toBeTruthy();
    expect(await screen.findByText(task)).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Delete" }).getAttribute("aria-disabled"),
    ).toBe("true");
  });

  it("should name each task once when several scales are in use", async () => {
    const prefix = uniqueName("bulk");
    const a = await createScale({ name: `${prefix}-a` });
    await createScale({ name: `${prefix}-b` });
    const task = await createUser(a);
    await renderScales();
    await search(prefix, 2);
    screen
      .getAllByRole("checkbox", { name: "Select" })
      .forEach((box) => fireEvent.click(box));
    await openContextMenu(a.name);
    await clickAndSettle("Delete");
    expect(await screen.findByText("Some of these scales are in use")).toBeTruthy();
    expect(await screen.findAllByText(task)).toHaveLength(1);
    expect(
      screen.getByRole("button", { name: "Delete" }).getAttribute("aria-disabled"),
    ).toBe("true");
  });

  it("should open the scale that it is asked to show", async () => {
    const s = await createScale();
    const onShowSelected = vi.fn();
    await renderScales(client, { selected: s.key, onShowSelected });
    expect(
      await screen.findByRole("region", { name: `${s.name} fields` }),
    ).toBeTruthy();
    await waitFor(() => expect(onShowSelected).toHaveBeenCalled());
  });

  it("should show an edit from another client", async () => {
    const s = await createScale();
    await renderScales();
    await search(s.name);
    const remote = createTestClient();
    await remote.scales.retrieve(s.key);
    await remote.scales.dispatch(
      s.key,
      scale.set({ path: ["scaledUnit"], value: "bar" }),
    );
    expect(await screen.findByText("V → bar")).toBeTruthy();
  });

  it("should not let a user who cannot edit scales change or create them", async () => {
    const s = await createScale({ serialNumber: uniqueName("sn") });
    const limited = await createTestClientWithPolicy(client, {
      name: uniqueName("policy"),
      objects: [scale.TYPE_RESOURCE_ID],
      actions: ["retrieve", "delete"],
    });
    await awaitGranted(limited, scale.TYPE_RESOURCE_ID, "delete");
    await renderScales(limited);
    await search(s.name, 1, limited);
    await openContextMenu(s.name);
    // Delete proves the menu's grants answered, so the missing Rename is the gate.
    expect(await screen.findByText("Delete")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByRole("button", { name: "Create scale" })).toBeNull();
    fireEvent.click(line(s.name));
    const fields = await screen.findByRole("region", { name: `${s.name} fields` });
    expect(await within(fields).findByText("Scale by")).toBeTruthy();
    expect(within(fields).queryByRole("textbox")).toBeNull();
  });
});
