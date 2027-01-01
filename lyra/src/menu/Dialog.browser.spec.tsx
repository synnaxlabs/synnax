// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { page, server, userEvent } from "vitest/browser";
import { cleanup } from "vitest-browser-react";

import { Dialog } from "@/dialog";
import { Menu } from "@/menu";
import { Select } from "@/select";
import {
  computed,
  height,
  placed,
  renderThemed,
  resolve,
  sideGaps,
  withScrollbars,
} from "@/styletest";

const openMenu = async (): Promise<HTMLElement> => {
  await renderThemed(
    <Dialog.Frame initialVisible>
      <Dialog.Trigger>Filter</Dialog.Trigger>
      <Menu.Dialog>
        <Menu.Menu>
          <Menu.Item itemKey="labels">Labels</Menu.Item>
        </Menu.Menu>
      </Menu.Dialog>
    </Dialog.Frame>,
  );
  const dialog = page.getByRole("dialog").element() as HTMLElement;
  await placed(dialog);
  return dialog;
};

interface OpenSelectProps {
  data?: string[];
  footer?: ReactNode;
}

const openSelect = async ({
  data = ["low", "high"],
  footer,
}: OpenSelectProps = {}): Promise<HTMLElement> => {
  await renderThemed(
    <Dialog.Frame initialVisible>
      <Select.Frame<string, undefined>
        multiple
        data={data}
        value={data}
        onChange={() => {}}
      >
        <Dialog.Trigger>Labels</Dialog.Trigger>
        <Select.Dialog surface="menu">
          <Select.Body<string> resourceName="label" onSearch={() => {}} footer={footer}>
            {({ key, ...p }) => (
              <Select.Item key={key} {...p}>
                {key}
              </Select.Item>
            )}
          </Select.Body>
        </Select.Dialog>
      </Select.Frame>
    </Dialog.Frame>,
  );
  const dialog = page.getByRole("dialog").element() as HTMLElement;
  await placed(dialog);
  return dialog;
};

describe("Menu.Dialog", () => {
  it("should draw the surface of a context menu", async () => {
    const dialog = await openMenu();
    expect(computed(dialog, "background-color")).toBe(
      resolve("var(--pluto-gray-l1-l2)"),
    );
    expect(computed(dialog, "border-top-color")).toBe(resolve("var(--pluto-gray-l6)"));
    expect(computed(dialog, "border-top-width")).toBe("1px");
    expect(computed(dialog, "border-top-left-radius")).toBe(
      resolve("var(--pluto-border-radius-large)", "border-top-left-radius"),
    );
    expect(computed(dialog, "padding-top")).toBe("6px");
    expect(computed(dialog, "box-shadow")).toBe(
      resolve("var(--pluto-shadow-overlay)", "box-shadow"),
    );
  });

  it("should draw its items at the menu size", async () => {
    await openMenu();
    const item = page.getByRole("menuitem", { name: "Labels" }).element();
    expect(height(item)).toBe(28);
    expect(computed(item, "font-size")).toBe("13px");
  });

  it("should light an item on hover with the context menu fill", async () => {
    await openMenu();
    const item = page.getByRole("menuitem", { name: "Labels" }).element();
    await userEvent.hover(item);
    expect(computed(item, "background-color")).toBe(resolve("var(--pluto-gray-l4)"));
  });

  describe("selection", () => {
    it("should draw its search as a select does, over a hairline", async () => {
      const dialog = await openSelect();
      const search = dialog.querySelector(".lyra-input") as HTMLElement;
      expect(height(search)).toBe(36);
      expect(computed(search, "background-color")).toBe(
        resolve("var(--pluto-gray-l3)"),
      );
      expect(computed(search, "border-top-width")).toBe("0px");
      expect(computed(search, "border-bottom-width")).toBe("1px");
      expect(computed(search, "border-bottom-color")).toBe(
        resolve("var(--pluto-gray-l7)"),
      );
      expect(computed(search, "font-size")).toBe("13px");
    });

    it("should span the search across the panel", async () => {
      const dialog = await openSelect();
      const search = dialog.querySelector(".lyra-input") as HTMLElement;
      const panel = dialog.getBoundingClientRect();
      const line = search.getBoundingClientRect();
      expect(line.left).toBe(panel.left + 1);
      expect(line.right).toBe(panel.right - 1);
      expect(line.top).toBe(panel.top + 1);
    });

    it("should list its options with no box, at the menu size", async () => {
      const dialog = await openSelect();
      const scroll = dialog.querySelector(".lyra-list__scroll") as HTMLElement;
      expect(computed(scroll, "border-top-width")).toBe("0px");
      expect(computed(scroll, "padding-top")).toBe("0px");
      const options = page.getByRole("option").elements();
      const low = mustAt(options, 0);
      const high = mustAt(options, 1);
      expect(height(low)).toBe(28);
      expect(computed(low, "font-size")).toBe("13px");
      expect(computed(low, "border-top-left-radius")).toBe(
        resolve("var(--pluto-border-radius-tiny)", "border-top-left-radius"),
      );
      expect(computed(low, "border-bottom-left-radius")).toBe("0px");
      expect(computed(high, "border-top-left-radius")).toBe("0px");
    });

    it("should draw a list with a footer with no frame", async () => {
      const dialog = await openSelect({
        footer: <Select.Item itemKey="none">None</Select.Item>,
      });
      const body = dialog.querySelector(".lyra-select__body") as HTMLElement;
      expect(computed(body, "border-top-width")).toBe("0px");
      expect(computed(body, "border-top-left-radius")).toBe("0px");
    });

    describe("scroll bar", () => {
      const measure = async (count: number) => {
        const data = Array.from({ length: count }, (_, i) => `Label ${i}`);
        const dialog = await openSelect({ data });
        const list = dialog.querySelector(".lyra-list__scroll") as HTMLElement;
        return {
          ...sideGaps(page.getByRole("option").first().element(), dialog),
          scrolls: list.scrollHeight > list.clientHeight,
          overflows: list.scrollWidth > list.clientWidth,
        };
      };

      it("should keep the place of its options in a list that scrolls", async () => {
        await withScrollbars(async () => {
          const short = await measure(2);
          expect(short).toMatchObject({ scrolls: false, overflows: false });
          await cleanup();
          expect(await measure(60)).toEqual({ ...short, scrolls: true });
        });
      });

      it.runIf(server.browser === "webkit")(
        "should inset its options by the same room on both sides",
        async () => {
          await withScrollbars(async () => {
            const { left, right } = await measure(60);
            expect(right).toBe(left);
          });
        },
      );
    });

    it("should give an empty list the height of one item", async () => {
      const dialog = await openSelect({ data: [] });
      const scroll = dialog.querySelector(".lyra-list__scroll") as HTMLElement;
      expect(computed(scroll, "min-height")).toBe(
        resolve("var(--pluto-height-medium)", "min-height"),
      );
    });
  });
});
