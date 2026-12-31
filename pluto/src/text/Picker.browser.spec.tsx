// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, project, Synnax, text } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { Input } from "@synnaxlabs/lyra/input";
import { color as xcolor, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, useState } from "react";
import { beforeAll, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Project } from "@/project";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { Text } from "@/text";

const client = createTestClient();
const roles = new RoleClients(client);

const RED: color.Ref = { type: "fixed", value: xcolor.construct("#E5484D") };
const BLUE: color.Ref = { type: "fixed", value: xcolor.construct("#0000FF") };

const createStyle = async (style: Partial<text.New> = {}): Promise<text.Style> =>
  await client.textStyles.create({
    name: uniqueName("style"),
    size: 20,
    weight: 600,
    ...style,
  });

const named = ({ key }: text.Style): text.Ref => ({ type: "named", key });

let wrapper: FC<PropsWithChildren>;
beforeAll(async () => {
  wrapper = await createAsyncSynnaxWrapper({ client });
});

interface Rendered {
  /** @returns what the item points at or holds. */
  value: () => text.Ref;
  /** @returns the color of the item itself. */
  color: () => color.Ref | undefined;
  /** Opens the picker, and returns its dialog. */
  open: () => Promise<HTMLElement>;
}

interface RenderParams {
  value: text.Ref;
  color?: color.Ref;
  project?: project.Key;
  as?: Synnax;
}

const renderFields = async ({
  value: initial,
  color: initialColor,
  project,
  as,
}: RenderParams): Promise<Rendered> => {
  let value = initial;
  let color = initialColor;
  const Harness = (): ReactElement => {
    const [item, setItem] = useState({ value: initial, color: initialColor });
    ({ value, color } = item);
    return (
      <Project.DocumentProvider value={project}>
        <Text.LookFields
          name="Title"
          value={item.value}
          color={item.color}
          fallback="#000000"
          onChange={(value, color = item.color) => setItem({ value, color })}
          onColorChange={(color) => setItem({ ...item, color })}
        />
      </Project.DocumentProvider>
    );
  };
  const inside = as == null ? wrapper : await createAsyncSynnaxWrapper({ client: as });
  // A render as a user who is not an admin suspends at first.
  await act(async () => {
    render(<Harness />, { wrapper: inside });
  });
  return {
    value: () => value,
    color: () => color,
    open: async () => {
      const trigger = await screen.findByRole("button", { name: /^Title style/ });
      await waitFor(() => expect(trigger).toBeEnabled());
      fireEvent.click(trigger);
      return await screen.findByRole("dialog");
    },
  };
};

/** @returns the names of the listed styles among these, in the order of the list. */
const listed = (dialog: HTMLElement, styles: text.Style[]): string[] => {
  const names = new Set(styles.map((s) => s.name));
  return within(dialog)
    .getAllByRole("option")
    .map((o) => o.getAttribute("aria-label") ?? "")
    .filter((name) => names.has(name));
};

/** @returns the line above the create button. */
const getDivider = (dialog: HTMLElement): HTMLElement => {
  const line = dialog.querySelector<HTMLElement>(".pluto-text-picker__divider");
  if (line == null) throw new Error("the picker has no divider");
  return line;
};

const setSize = (dialog: HTMLElement, size: string): void => {
  const field = within(dialog).getByRole("textbox", { name: "Size" });
  fireEvent.focus(field);
  fireEvent.change(field, { target: { value: size } });
  fireEvent.blur(field);
};

const getTrigger = (): HTMLElement =>
  screen.getByRole("button", { name: /^Title style/ });

const openMenu = async (dialog: HTMLElement, { name }: text.Style): Promise<void> => {
  fireEvent.contextMenu(await within(dialog).findByRole("option", { name }));
};

describe("Text.Picker", () => {
  describe("library", () => {
    it("should point the item at a picked style", async () => {
      const [before, after] = [await createStyle(), await createStyle()];
      const c = await renderFields({ value: named(before) });
      const dialog = await c.open();
      fireEvent.click(await within(dialog).findByRole("option", { name: after.name }));
      expect(c.value()).toEqual(named(after));
      expect(getTrigger()).toHaveAccessibleName(`Title style ${after.name}`);
    });

    it("should point the item at the style that the keys reach", async () => {
      const style = await createStyle();
      const c = await renderFields({ value: named(style) });
      const dialog = await c.open();
      await within(dialog).findByRole("option", { name: style.name });
      const names = within(dialog)
        .getAllByRole("option")
        .map((o) => o.getAttribute("aria-label"));
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await waitFor(() => expect(c.value()).not.toEqual(named(style)));
      expect(names).toContain(getTrigger().textContent);
    });

    it("should list the global styles and those of the project by size", async () => {
      const [own, other] = await client.projects.create([
        { name: uniqueName("own") },
        { name: uniqueName("other") },
      ]);
      const small = await createStyle({ size: 9 });
      const light = await createStyle({ size: 40, weight: 400, project: own.key });
      const bold = await createStyle({ size: 40, weight: 700 });
      const foreign = await createStyle({ size: 41, project: other.key });
      const c = await renderFields({ value: named(small), project: own.key });
      const dialog = await c.open();
      await waitFor(() =>
        expect(listed(dialog, [small, light, bold, foreign])).toEqual([
          bold.name,
          light.name,
          small.name,
        ]),
      );
    });

    it("should say the size and the weight of a style, by number with no name", async () => {
      const style = await createStyle({ size: 18, weight: 700 });
      const c = await renderFields({ value: named(style) });
      const dialog = await c.open();
      const option = await within(dialog).findByRole("option", { name: style.name });
      expect(option.textContent).toContain("18 px, 700");
    });

    it("should be off while the style is not loaded", async () => {
      const style = await createStyle();
      await client.textStyles.delete(style.key);
      await renderFields({ value: named(style) });
      expect(
        await screen.findByRole("button", { name: /^Title style/ }),
      ).toBeDisabled();
    });
  });

  describe("several items", () => {
    const LOOK: text.Ref = { type: "fixed", size: 20, weight: 600 };

    const renderPicker = async (values: text.Ref[]): Promise<void> => {
      await act(async () => {
        render(
          <Input.Item label="Title style">
            <Text.Picker values={values} onChange={() => {}} />
          </Input.Item>,
          { wrapper },
        );
      });
    };

    it("should be off while the style of one of them is not loaded", async () => {
      await renderPicker([LOOK, { type: "named", key: uuid.create() }]);
      expect(getTrigger()).toBeDisabled();
    });

    it("should show no option as picked where they point at two styles", async () => {
      const styles = [await createStyle(), await createStyle()];
      await renderPicker(styles.map(named));
      await waitFor(() => expect(getTrigger()).toHaveTextContent("Mixed"));
      fireEvent.click(getTrigger());
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByRole("option", { name: styles[0].name });
      expect(within(dialog).queryByRole("option", { selected: true })).toBeNull();
    });

    it("should tell a style from an equal look that an item holds", async () => {
      const style = await createStyle({ size: 20, weight: 600 });
      await renderPicker([named(style), LOOK]);
      await waitFor(() => expect(getTrigger()).toHaveTextContent("Mixed"));
    });
  });

  describe("custom", () => {
    it("should open on the size and the weight that the item holds", async () => {
      const c = await renderFields({ value: { type: "fixed", size: 19, weight: 700 } });
      const dialog = await c.open();
      expect(getTrigger()).toHaveAccessibleName("Title style 19 px, 700");
      expect(within(dialog).getByRole("textbox", { name: "Size" })).toHaveValue("19");
      expect(within(dialog).getByRole("button", { name: "700" })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
    });

    it("should take the item off its style on a new size", async () => {
      const style = await createStyle({ size: 20, weight: 500 });
      const c = await renderFields({ value: named(style) });
      const dialog = await c.open();
      fireEvent.click(within(dialog).getByText("Custom"));
      setSize(dialog, "23");
      await waitFor(() =>
        expect(c.value()).toEqual({ type: "fixed", size: 23, weight: 500 }),
      );
      expect(c.color()).toBeUndefined();
      expect((await client.textStyles.retrieve(style.key)).size).toBe(20);
    });

    it("should keep the color that only the style gave", async () => {
      const style = await createStyle({ color: RED });
      const c = await renderFields({ value: named(style) });
      const dialog = await c.open();
      fireEvent.click(within(dialog).getByText("Custom"));
      fireEvent.click(within(dialog).getByRole("button", { name: "Light" }));
      expect(c.value()).toEqual({ type: "fixed", size: 20, weight: 250 });
      expect(c.color()).toEqual(RED);
    });

    it("should leave the color of the item alone", async () => {
      const style = await createStyle({ color: RED });
      const c = await renderFields({ value: named(style), color: BLUE });
      const dialog = await c.open();
      fireEvent.click(within(dialog).getByText("Custom"));
      fireEvent.click(within(dialog).getByRole("button", { name: "Light" }));
      expect(c.color()).toEqual(BLUE);
    });
  });

  describe("create", () => {
    const fillName = async (name: string): Promise<void> => {
      const field = await screen.findByRole("textbox", { name: /^Name/ });
      fireEvent.change(field, { target: { value: name } });
    };

    it("should create nothing before Create", async () => {
      const c = await renderFields({ value: { type: "fixed", size: 19, weight: 500 } });
      const dialog = await c.open();
      fireEvent.click(await within(dialog).findByText("Save to library"));
      const name = uniqueName("style");
      await fillName(name);
      fireEvent.click(screen.getByRole("button", { name: "Back" }));
      expect(await screen.findByText("Save to library")).toBeTruthy();
      expect(
        (await client.textStyles.retrieve({})).filter((s) => s.name === name),
      ).toEqual([]);
      expect(c.value()).toEqual({ type: "fixed", size: 19, weight: 500 });
    });

    it("should point the item at the style that it saves its look to", async () => {
      const c = await renderFields({ value: { type: "fixed", size: 19, weight: 500 } });
      const dialog = await c.open();
      fireEvent.click(await within(dialog).findByText("Save to library"));
      const name = uniqueName("style");
      await fillName(name);
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
      await waitFor(() => expect(c.value().type).toBe("named"));
      const ref = c.value();
      if (ref.type !== "named") throw new Error("expected a link");
      expect(await client.textStyles.retrieve(ref.key)).toMatchObject({
        name,
        size: 19,
        weight: 500,
      });
    });

    it("should set the create button apart with a line as wide as an option", async () => {
      const style = await createStyle();
      const c = await renderFields({ value: named(style) });
      const dialog = await c.open();
      const option = await within(dialog).findByRole("option", { name: style.name });
      const button = await within(dialog).findByRole("button", {
        name: "Create style",
      });
      const line = getDivider(dialog).getBoundingClientRect();
      for (const el of [option, button]) {
        const { left, right } = el.getBoundingClientRect();
        expect([line.left, line.right]).toEqual([left, right]);
      }
    });

    it("should offer no create to a user who cannot create", async () => {
      const style = await createStyle();
      const c = await renderFields({
        value: named(style),
        as: await roles.get("Viewer"),
      });
      const dialog = await c.open();
      await within(dialog).findByRole("option", { name: style.name });
      await act(async () => {});
      expect(within(dialog).queryByText("Create style")).toBeNull();
      expect(getDivider(dialog)).not.toBeVisible();
    });
  });

  describe("edit", () => {
    it("should edit a style from its menu and say how many places use it", async () => {
      const style = await createStyle({ size: 20 });
      const proj = await client.projects.create({ name: uniqueName("project") });
      await client.linePlots.create({
        name: uniqueName("plot"),
        project: proj.key,
        title: { textStyle: named(style) },
      });
      const c = await renderFields({ value: named(style) });
      await openMenu(await c.open(), style);
      fireEvent.click(await screen.findByText("Edit"));
      expect(await screen.findByText("Used by 1")).toBeTruthy();
      setSize(await screen.findByRole("dialog"), "26");
      await waitFor(async () =>
        expect((await client.textStyles.retrieve(style.key)).size).toBe(26),
      );
      expect(c.value()).toEqual(named(style));
    });

    it("should open no menu for a user who cannot update", async () => {
      const style = await createStyle();
      const c = await renderFields({
        value: named(style),
        as: await roles.get("Viewer"),
      });
      await openMenu(await c.open(), style);
      await act(async () => {});
      expect(screen.queryByText("Edit")).toBeNull();
    });
  });
});

describe("Text.LookFields", () => {
  it("should keep the item on its style when it takes a color of its own", async () => {
    const style = await createStyle();
    const c = await renderFields({ value: named(style) });
    const box = screen.getByRole("textbox", { name: "Title color" });
    fireEvent.focus(box);
    fireEvent.change(box, { target: { value: "0000ff" } });
    fireEvent.blur(box);
    await waitFor(() => expect(c.color()).toEqual(BLUE));
    expect(c.value()).toEqual(named(style));
  });

  it("should take one width while Auto and while a hex", async () => {
    const style = await createStyle();
    const width = (): number => {
      const box = screen.getByRole("textbox", { name: "Title color" });
      const field = box.closest(".lyra-color-input");
      if (field == null) throw new Error("expected a color field");
      return field.getBoundingClientRect().width;
    };
    await renderFields({ value: named(style) });
    const auto = width();
    const box = screen.getByRole("textbox", { name: "Title color" });
    fireEvent.focus(box);
    fireEvent.change(box, { target: { value: "0000ff" } });
    fireEvent.blur(box);
    await waitFor(() => expect(box).toHaveValue("0000ff"));
    expect(width()).toBe(auto);
  });
});
