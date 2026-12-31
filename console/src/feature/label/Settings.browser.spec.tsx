// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { label, NotFoundError, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { color } from "@synnaxlabs/x";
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

import { Label } from "@/feature/label";
import { createTestLabel, createTestLabelName } from "@/platform/label/testutil";
import { Modals } from "@/platform/modals";
import {
  awaitGranted,
  awaitOptionCount,
  awaitTextEditingElement,
  clickAndSettle,
  commitTextEdit,
  createConsoleWrapper,
  openContextMenu,
  searchList,
} from "@/testutil";

const client = createTestClient();

const createLabel = async (name = uniqueName("label")): Promise<label.Label> =>
  await createTestLabel(client, { name, color: { type: "fixed", value: "#0000FF" } });

const renderLabels = async (as: Synnax = client): Promise<void> => {
  const { wrapper: Console } = await createConsoleWrapper({ client: as });
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      {children}
      <Modals.Stack />
    </Console>
  );
  await act(async () => {
    render(<Label.Settings />, { wrapper });
  });
};

// The Core holds labels from other tests, so each test searches until only its own
// labels are listed.
const search = async (term: string, count = 1, as: Synnax = client): Promise<void> =>
  await searchList(as, "Search labels", term, count);

const optionNames = (): Array<string | null> =>
  screen.getAllByRole("option").map((o) => o.getAttribute("aria-label"));

/** Holds the Core's answers to label creates until the returned function runs. */
const holdLabelCreates = (): (() => void) => {
  const { promise, resolve } = Promise.withResolvers<void>();
  const real = globalThis.fetch;
  const spy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const res = await real(input, init);
    const url = input instanceof Request ? input.url : input.toString();
    if (url.endsWith("/label/create")) await promise;
    return res;
  });
  onTestFinished(() => {
    resolve();
    spy.mockRestore();
  });
  return resolve;
};

const deleted = async (key: label.Key): Promise<boolean> => {
  try {
    await client.labels.retrieve(key);
    return false;
  } catch (e) {
    return NotFoundError.matches(e);
  }
};

describe("Label.Settings", () => {
  it("should create a label from Create label", async () => {
    await renderLabels();
    await clickAndSettle("Create label");
    const name = createTestLabelName(client);
    fireEvent.change(await screen.findByPlaceholderText("Label name"), {
      target: { value: name },
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
    });
    await expect
      .poll(async () => (await client.labels.retrieve({ name: [name] })).length)
      .toBe(1);
  });

  it("should keep the create item open and empty after a create", async () => {
    await renderLabels();
    await clickAndSettle("Create label");
    const name = createTestLabelName(client);
    fireEvent.change(await screen.findByPlaceholderText("Label name"), {
      target: { value: name },
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
    });
    await screen.findByText(name);
    // The list can show the label before the create resolves and remounts the item.
    await waitFor(() =>
      expect(screen.getByPlaceholderText("Label name")).toHaveProperty("value", ""),
    );
  });

  it("should show the Core's refusal of a taken name under the name field", async () => {
    const existing = await createLabel();
    await renderLabels();
    await clickAndSettle("Create label");
    const field = await screen.findByPlaceholderText("Label name");
    const controls = [
      field,
      screen.getByLabelText("Label color"),
      screen.getByRole("button", { name: "Create" }),
      screen.getByRole("button", { name: "Cancel" }),
    ];
    const centers = (): number[] =>
      controls.map((el) => {
        const { top, height } = el.getBoundingClientRect();
        return top + height / 2;
      });
    const before = centers();
    for (const center of before) expect(center).toBeCloseTo(before[0], 0);
    fireEvent.change(field, { target: { value: existing.name } });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
    });
    const help = await screen.findByText(
      `A label named ${existing.name} already exists`,
    );
    expect(field.getAttribute("aria-invalid")).toBe("true");
    expect(field.getAttribute("aria-describedby")).toBe(help.id);
    expect(centers()).toEqual(before);
    const name = createTestLabelName(client);
    fireEvent.change(field, { target: { value: name } });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
    });
    await screen.findByText(name);
    const labels = await client.labels.retrieve({ name: [existing.name] });
    expect(labels.map(({ key }) => key)).toEqual([existing.key]);
  });

  it("should list a new label first until the page closes", async () => {
    const prefix = uniqueName("order");
    await createLabel(`${prefix}-a`);
    await renderLabels();
    await search(prefix);
    await clickAndSettle("Create label");
    const created = createTestLabelName(client, `${prefix}-z`);
    fireEvent.change(await screen.findByPlaceholderText("Label name"), {
      target: { value: created },
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
    });
    await awaitOptionCount(2);
    expect(optionNames()).toEqual([created, `${prefix}-a`]);
  });

  it("should list a new label first before the Core answers", async () => {
    const prefix = uniqueName("order");
    await createLabel(`${prefix}-a`);
    await renderLabels();
    await search(prefix);
    const release = holdLabelCreates();
    await clickAndSettle("Create label");
    const created = createTestLabelName(client, `${prefix}-z`);
    fireEvent.change(await screen.findByPlaceholderText("Label name"), {
      target: { value: created },
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
    });
    await waitFor(() => expect(optionNames()).toEqual([created, `${prefix}-a`]));
    release();
    await waitFor(() =>
      expect(screen.getByPlaceholderText("Label name")).toHaveProperty("value", ""),
    );
    expect(optionNames()).toEqual([created, `${prefix}-a`]);
  });

  it("should rename a label from its menu", async () => {
    const l = await createLabel();
    await renderLabels();
    await search(l.name);
    await openContextMenu(l.name);
    await clickAndSettle("Rename");
    const name = uniqueName("renamed");
    commitTextEdit(await awaitTextEditingElement(), name);
    await expect
      .poll(async () => (await client.labels.retrieve(l.key)).name)
      .toBe(name);
  });

  it("should recolor a label from its swatch", async () => {
    const l = await createLabel();
    await renderLabels();
    await search(l.name);
    const line = screen.getByRole("option", { name: l.name });
    fireEvent.click(within(line).getByRole("button", { name: "Color" }));
    fireEvent.change(await screen.findByLabelText("Hex"), {
      target: { value: "123456" },
    });
    await act(async () => {
      fireEvent.keyDown(screen.getByLabelText("Hex"), {
        key: "Escape",
        code: "Escape",
      });
    });
    await expect
      .poll(async () => (await client.labels.retrieve(l.key)).color)
      .toEqual({ type: "fixed", value: color.construct("#123456") });
  });

  it("should recolor a label with a named color from its swatch", async () => {
    const l = await createLabel();
    const named = await client.colors.create({
      name: uniqueName("named"),
      light: "#123456",
    });
    await renderLabels();
    await search(l.name);
    const line = screen.getByRole("option", { name: l.name });
    fireEvent.click(within(line).getByRole("button", { name: "Color" }));
    fireEvent.click(await screen.findByText("Library"));
    fireEvent.change(screen.getByPlaceholderText("Search colors"), {
      target: { value: named.name },
    });
    fireEvent.click(await screen.findByRole("button", { name: named.name }));
    await expect
      .poll(async () => (await client.labels.retrieve(l.key)).color)
      .toEqual({ type: "named", key: named.key });
  });

  it("should offer a label no color of a project", async () => {
    const project = await client.projects.create({ name: uniqueName("project") });
    const [shared, owned] = await client.colors.create([
      { name: uniqueName("color"), light: "#00FF00" },
      { name: uniqueName("color"), light: "#0000FF", project: project.key },
    ]);
    const l = await createLabel();
    await renderLabels();
    await search(l.name);
    const line = screen.getByRole("option", { name: l.name });
    fireEvent.click(within(line).getByRole("button", { name: "Color" }));
    fireEvent.click(await screen.findByText("Library"));
    expect(await screen.findByRole("button", { name: shared.name })).toBeDefined();
    expect(screen.queryByRole("button", { name: owned.name })).toBeNull();
  });

  it("should delete every selected label at once after confirming", async () => {
    const prefix = uniqueName("bulk");
    const a = await createLabel(`${prefix}-a`);
    const b = await createLabel(`${prefix}-b`);
    await renderLabels();
    await search(prefix, 2);
    screen
      .getAllByRole("checkbox", { name: "Select" })
      .forEach((box) => fireEvent.click(box));
    await openContextMenu(a.name);
    expect(screen.queryByText("Rename")).toBeNull();
    await clickAndSettle("Delete");
    const confirm = await screen.findByRole("button", { name: "Delete" });
    await act(async () => {
      fireEvent.click(confirm);
    });
    await expect.poll(async () => await deleted(a.key)).toBe(true);
    await expect.poll(async () => await deleted(b.key)).toBe(true);
  });

  it("should show a rename from another client", async () => {
    const l = await createLabel();
    await renderLabels();
    await search(l.name);
    const remote = createTestClient();
    await remote.labels.retrieve(l.key);
    const next = uniqueName("label");
    await remote.labels.dispatch(l.key, label.set({ path: ["name"], value: next }));
    expect(await screen.findByText(next)).toBeTruthy();
  });

  it("should drop a label that another client deletes", async () => {
    const l = await createLabel();
    await renderLabels();
    await search(l.name);
    await createTestClient().labels.delete(l.key);
    expect(await screen.findByText("No labels")).toBeTruthy();
  });

  it("should drop a label deleted while a create renders the lines again", async () => {
    const prefix = uniqueName("gone");
    const l = await createLabel(`${prefix}-a`);
    await renderLabels();
    await search(prefix);
    await clickAndSettle("Create label");
    const created = createTestLabelName(client, `${prefix}-z`);
    fireEvent.change(await screen.findByPlaceholderText("Label name"), {
      target: { value: created },
    });
    const create = screen.getByRole("button", { name: "Create" });
    // The create renders the lines again before the list reads the delete.
    await client.labels.delete(l.key, {
      onOptimistic: () => {
        fireEvent.click(create);
      },
    });
    await waitFor(() => expect(optionNames()).toEqual([created]));
  });

  it("should not let a user who cannot edit labels change or create them", async () => {
    const l = await createLabel();
    const limited = await createTestClientWithPolicy(client, {
      name: uniqueName("policy"),
      objects: [label.TYPE_RESOURCE_ID],
      actions: ["retrieve", "delete"],
    });
    await awaitGranted(limited, label.TYPE_RESOURCE_ID, "delete");
    await renderLabels(limited);
    await search(l.name, 1, limited);
    const line = screen.getByRole("option", { name: l.name });
    await openContextMenu(l.name);
    // Delete proves the menu's grants answered, so the missing Rename is the gate.
    expect(await screen.findByText("Delete")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    const swatch = within(line).getByRole("button", { name: "Color" });
    expect(swatch.getAttribute("aria-disabled")).toBe("true");
    expect(screen.queryByRole("button", { name: "Create label" })).toBeNull();
  });
});
