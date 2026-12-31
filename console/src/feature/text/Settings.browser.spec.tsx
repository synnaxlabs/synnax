// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type lineplot, NotFoundError, type Synnax, text } from "@synnaxlabs/client";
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
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, onTestFinished } from "vitest";
import { server, userEvent } from "vitest/browser";

import { Text } from "@/feature/text";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import {
  awaitGranted,
  awaitTextEditingElement,
  clickAndSettle,
  commitTextEdit,
  createConsoleWrapper,
  createTestClientWithGrants,
  getBySelector,
  openContextMenu,
  searchList,
} from "@/testutil";

const client = createTestClient();

const createStyle = async (style: Partial<text.New> = {}): Promise<text.Style> =>
  await client.textStyles.create({
    name: uniqueName("style"),
    size: 20,
    weight: 600,
    ...style,
  });

/** Reads the style from the Core, past every cache. */
const readStored = async (key: text.Key): Promise<text.Style> =>
  await createTestClient().textStyles.retrieve(key);

// Chromium and WebKit can run at once against one Core, so each edits its own built-in.
const EDITED_BUILTIN = server.browser === "webkit" ? 0 : 1;

const retrieveBuiltin = async (index: number): Promise<text.Style> => {
  const shipped = (await client.textStyles.retrieveBuiltins()).at(index);
  if (shipped == null) throw new Error("the Core ships no text styles");
  return shipped;
};

/** Creates a line plot whose title takes the style. */
const createUser = async ({ key }: text.Style): Promise<lineplot.LinePlot> => {
  const { key: project } = await client.projects.create({
    name: uniqueName("project"),
  });
  return await client.linePlots.create({
    name: uniqueName("plot"),
    project,
    title: { textStyle: { type: "named", key } },
  });
};

const renderStyles = async (as: Synnax = client): Promise<void> => {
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
    render(<Text.Settings />, { wrapper });
  });
};

// The Core holds styles from other tests, so a test that reads the order searches until
// only its own styles are listed.
const search = async (term: string, count: number): Promise<void> =>
  await searchList(client, "Search text styles", term, count);

const findStyle = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("option", { name });

const optionNames = (): Array<string | null> =>
  screen.getAllByRole("option").map((o) => o.getAttribute("aria-label"));

describe("Text.Settings", () => {
  it("should create a style from the fields of the create item", async () => {
    await renderStyles();
    await clickAndSettle("Create text style");
    const name = uniqueName("style");
    const field = await screen.findByPlaceholderText("Text style name");
    fireEvent.change(field, { target: { value: name } });
    const size = screen.getAllByRole("textbox", { name: "Size" })[0];
    fireEvent.change(size, { target: { value: "32" } });
    fireEvent.blur(size);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
    });
    await findStyle(name);
    // The list shows the style before the Core stores it.
    await expect
      .poll(async () =>
        (await client.textStyles.retrieve({})).find((s) => s.name === name),
      )
      .toMatchObject({ size: 32, weight: 400 });
  });

  it("should list the largest text first, and the bolder of one size first", async () => {
    const prefix = uniqueName("order");
    await createStyle({ name: `${prefix}-a`, size: 12, weight: 400 });
    await createStyle({ name: `${prefix}-b`, size: 30, weight: 400 });
    await createStyle({ name: `${prefix}-c`, size: 30, weight: 700 });
    await renderStyles();
    await search(prefix, 3);
    expect(optionNames()).toEqual([`${prefix}-c`, `${prefix}-b`, `${prefix}-a`]);
  });

  it("should draw each name in the look of its style, up to a height the list holds", async () => {
    const small = await createStyle({
      size: 24,
      weight: 700,
      color: { type: "fixed", value: "#FF0000" },
    });
    const large = await createStyle({ size: 120, weight: 300 });
    await renderStyles();
    const look = async ({ name }: text.Style): Promise<CSSStyleDeclaration> =>
      getComputedStyle(within(await findStyle(name)).getByText(name));
    expect(await look(small)).toMatchObject({
      fontSize: "24px",
      fontWeight: "700",
      color: "rgb(255, 0, 0)",
    });
    const { fontSize, fontWeight } = await look(large);
    expect(parseFloat(fontSize)).toBeLessThan(large.size);
    expect(parseFloat(fontSize)).toBeGreaterThan(small.size);
    expect(fontWeight).toBe("300");
  });

  it("should show the whole size, every weight, and the color", async () => {
    // The longest values: a weight with no name gets a button of its own, and a color
    // that is not opaque has eight digits.
    const style = await createStyle({
      size: 120,
      weight: 1000,
      color: { type: "fixed", value: "#FF000080" },
    });
    await renderStyles();
    const option = await findStyle(style.name);
    const item = within(option);
    const size = item.getByRole("textbox", { name: "Size" });
    expect(size.scrollWidth).toBeLessThanOrEqual(size.clientWidth);
    const weight = item.getByRole("button", { name: "1000", pressed: true });
    const color = option.querySelector(".lyra-color-input");
    if (color == null) throw new Error("expected a color field");
    const rightOf = (el: Element): number => el.getBoundingClientRect().right;
    const leftOf = (heading: string): number =>
      screen.getByText(heading).getBoundingClientRect().left;
    expect(rightOf(weight)).toBeLessThanOrEqual(leftOf("Color"));
    expect(rightOf(color)).toBeLessThanOrEqual(leftOf("Used by"));
  });

  it("should offer a global style no color of a project", async () => {
    const project = await client.projects.create({ name: uniqueName("project") });
    const [shared, owned] = await client.colors.create([
      { name: uniqueName("color"), light: "#00FF00" },
      { name: uniqueName("color"), light: "#0000FF", project: project.key },
    ]);
    const { name } = await createStyle();
    await renderStyles();
    fireEvent.click(
      getBySelector<HTMLElement>(await findStyle(name), ".lyra-color-swatch"),
    );
    expect(await screen.findByRole("button", { name: shared.name })).toBeDefined();
    expect(screen.queryByRole("button", { name: owned.name })).toBeNull();
  });

  it("should save an edit of the size, and move on to the weight with Tab", async () => {
    const prefix = uniqueName("edit");
    const style = await createStyle({ name: `${prefix}-a`, size: 12 });
    await createStyle({ name: `${prefix}-b`, size: 20 });
    await renderStyles();
    await search(prefix, 2);
    const size = within(await findStyle(style.name)).getByRole("textbox", {
      name: "Size",
    });
    await userEvent.fill(size, "40");
    await userEvent.tab();
    await expect.poll(async () => (await readStored(style.key)).size).toBe(40);
    await waitFor(() => expect(optionNames()[0]).toBe(style.name));
    const item = await findStyle(style.name);
    expect(item.contains(document.activeElement)).toBe(true);
  });

  it("should rename a style from its menu", async () => {
    const style = await createStyle();
    await renderStyles();
    await openContextMenu(style.name);
    await clickAndSettle("Rename");
    const name = uniqueName("renamed");
    commitTextEdit(await awaitTextEditingElement(), name);
    await expect.poll(async () => (await readStored(style.key)).name).toBe(name);
  });

  it("should mark an edited built-in and restore the values Synnax ships", async () => {
    const shipped = await retrieveBuiltin(EDITED_BUILTIN);
    await client.textStyles.retrieve(shipped.key);
    // A failed restore must not leave the built-in edited for later specs.
    onTestFinished(async () => {
      await client.textStyles.dispatch(
        shipped.key,
        text.set({ path: ["weight"], value: shipped.weight }),
      );
    });
    await renderStyles();
    const item = await findStyle(shipped.name);
    expect(within(item).getByText("Built-in")).toBeTruthy();
    await client.textStyles.dispatch(
      shipped.key,
      text.set({ path: ["weight"], value: 900 }),
    );
    expect(await within(item).findByText("Edited")).toBeTruthy();
    await openContextMenu(shipped.name);
    await clickAndSettle("Restore default");
    await expect
      .poll(async () => (await readStored(shipped.key)).weight)
      .toBe(shipped.weight);
    await waitFor(() => expect(within(item).queryByText("Edited")).toBeNull());
  });

  it("should leave built-ins out of a delete", async () => {
    const shipped = await retrieveBuiltin(2);
    const custom = await createStyle();
    await renderStyles();
    for (const name of [custom.name, shipped.name])
      fireEvent.click(
        within(await findStyle(name)).getByRole("checkbox", { name: "Select" }),
      );
    await openContextMenu(custom.name);
    await clickAndSettle("Delete");
    expect(
      await screen.findByText(`Are you sure you want to delete ${custom.name}?`),
    ).toBeTruthy();
    const confirm = await screen.findByRole("button", { name: "Delete" });
    await act(async () => {
      fireEvent.click(confirm);
    });
    await expect
      .poll(async () => {
        try {
          await readStored(custom.key);
          return false;
        } catch (e) {
          return NotFoundError.matches(e);
        }
      })
      .toBe(true);
    expect((await readStored(shipped.key)).key).toBe(shipped.key);
  });

  it("should say on delete that text loses the color of the style", async () => {
    const plain = await createStyle();
    const colored = await createStyle({ color: { type: "fixed", value: "#FF0000" } });
    await renderStyles();
    const openDelete = async ({ name }: text.Style): Promise<void> => {
      await openContextMenu(name);
      await clickAndSettle("Delete");
      await screen.findByText(`Are you sure you want to delete ${name}?`);
    };
    await openDelete(plain);
    expect(screen.queryByText(/but not its color/)).toBeNull();
    await clickAndSettle("Cancel");
    await openDelete(colored);
    expect(screen.getByText(/but not its color/)).toBeTruthy();
  });

  it("should count the documents that use a style as they change", async () => {
    const style = await createStyle();
    const user = await createUser(style);
    await renderStyles();
    const item = within(await findStyle(style.name));
    expect(await item.findByText("Used by 1")).toBeTruthy();
    await createUser(style);
    expect(await item.findByText("Used by 2")).toBeTruthy();
    await client.linePlots.delete(user.key);
    expect(await item.findByText("Used by 1")).toBeTruthy();
  });

  it("should list the documents that use a style from its menu", async () => {
    const style = await createStyle();
    const user = await createUser(style);
    await renderStyles();
    await within(await findStyle(style.name)).findByText("Used by 1");
    await openContextMenu(style.name);
    const usedBy = await screen.findByRole("menuitem", { name: "Used by" });
    await act(async () => {
      fireEvent.click(usedBy);
    });
    expect(await screen.findByText(user.name)).toBeTruthy();
  });

  it("should not offer to delete a built-in", async () => {
    const shipped = await retrieveBuiltin(2);
    await awaitGranted(client, text.resourceID(shipped.key), "delete");
    await renderStyles();
    await findStyle(shipped.name);
    await openContextMenu(shipped.name);
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.queryByText("Delete")).toBeNull();
  });

  it("should only show the styles to a user who cannot change them", async () => {
    const style = await createStyle();
    const limited = await createTestClientWithGrants(client, {
      retrieve: [text.TYPE_RESOURCE_ID],
    });
    await renderStyles(limited);
    const item = await findStyle(style.name);
    expect(within(item).getByText(style.name)).toBeTruthy();
    expect(within(item).queryByRole("textbox", { name: "Size" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Create text style" })).toBeNull();
  });
});
