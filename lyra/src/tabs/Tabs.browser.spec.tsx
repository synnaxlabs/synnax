// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Icon } from "@/icon";
import { computed, renderThemed, resolve } from "@/styletest";
import { Tabs } from "@/tabs";
import { clickInPage } from "@/testutil";
import { Text } from "@/text";

const renderTabs = async (
  variant?: Tabs.Variant,
): Promise<{
  tab: (name: string) => Element;
  icon: (name: string) => Element;
  strip: Element;
  panel: (text: string) => Element | null;
}> => {
  const { getByRole, getByText } = await renderThemed(
    <Tabs.Frame initialValue="a">
      <Tabs.Selector variant={variant}>
        <Tabs.Tab itemKey="a">
          <Icon.Range />
          Tab A
        </Tabs.Tab>
        <Tabs.Tab itemKey="b">
          <Icon.Range />
          Tab B
        </Tabs.Tab>
      </Tabs.Selector>
      <Tabs.Content itemKey="a">Content A</Tabs.Content>
      <Tabs.Content itemKey="b">Content B</Tabs.Content>
    </Tabs.Frame>,
  );
  const tab = (name: string): Element => getByRole("tab", { name }).element();
  return {
    tab,
    icon: (name) => {
      const svg = tab(name).querySelector(":scope > .lyra-icon");
      if (svg == null) throw new Error(`${name} draws no icon`);
      return svg;
    },
    strip: getByRole("tablist").element(),
    panel: (text) => getByText(text).query(),
  };
};

describe("Tabs", () => {
  it("should mark the selected tab in the subtle selection tier", async () => {
    const { tab } = await renderTabs();
    const selected = tab("Tab A");
    expect(computed(selected, "background-color")).toBe(
      resolve("var(--pluto-selected-subtle-bg)"),
    );
    expect(computed(selected, "color")).toBe(
      resolve("var(--pluto-selected-subtle-color)"),
    );
    expect(computed(selected, "box-shadow")).toContain(
      resolve("var(--pluto-selected-subtle-border-color)"),
    );
  });

  it("should shade an unselected tab and fill it on hover", async () => {
    const { tab } = await renderTabs();
    const other = tab("Tab B");
    expect(computed(other, "color")).toBe(resolve("var(--pluto-gray-l9)"));
    await userEvent.hover(other);
    expect(computed(other, "background-color")).toBe(
      resolve("var(--pluto-fill-hover)"),
    );
  });

  it("should fit every tab inside the strip at one height", async () => {
    const { tab, strip } = await renderTabs();
    const a = tab("Tab A").getBoundingClientRect();
    const b = tab("Tab B").getBoundingClientRect();
    const s = strip.getBoundingClientRect();
    expect(a.height).toBe(b.height);
    expect(a.top).toBeGreaterThanOrEqual(s.top);
    expect(a.bottom).toBeLessThanOrEqual(s.bottom);
  });

  it("should show only the selected panel", async () => {
    const { panel } = await renderTabs();
    expect(panel("Content A")?.checkVisibility()).toBe(true);
    expect(panel("Content B")?.checkVisibility() ?? false).toBe(false);
  });

  it("should give fixed tabs one width", async () => {
    const { tab } = await renderTabs("pill");
    expect(tab("Tab A").getBoundingClientRect().width).toBe(
      tab("Tab B").getBoundingClientRect().width,
    );
  });

  describe.each(["pill", "default"] as const)("fixed %s tabs", (variant) => {
    it.each([
      ["with room", 3, "--pluto-tabs-tab-width"],
      ["that scrolls", 12, "--pluto-tabs-tab-min-width"],
    ])("should keep one width on a click in a strip %s", async (_, count, token) => {
      const keys = Array.from({ length: count }, (_, i) => `Tab ${i}`);
      const { getByRole } = await renderThemed(
        <div style={{ width: 640 }}>
          <Tabs.Frame initialValue={keys[0]}>
            <Tabs.Selector variant={variant} sizing="fixed">
              {keys.map((key) => (
                <Tabs.Tab key={key} itemKey={key}>
                  <Icon.Range />
                  <Text.Text overflow="fade">{key}</Text.Text>
                </Tabs.Tab>
              ))}
            </Tabs.Selector>
          </Tabs.Frame>
        </div>,
      );
      const width = resolve(computed(getByRole("tablist").element(), token), "width");
      const tabs = getByRole("tab").elements();
      const widths = (): string[] => tabs.map((tab) => computed(tab, "width"));
      expect(widths()).toEqual(keys.map(() => width));
      await clickInPage(mustAt(tabs, 1));
      await expect
        .poll(() => mustAt(tabs, 1).getAttribute("aria-selected"))
        .toBe("true");
      expect(widths()).toEqual(keys.map(() => width));
    });
  });

  describe("elastic tabs", () => {
    const LABELS = ["LOX", "Chamber pressures", "Injector temperatures, fuel side"];

    const renderElastic = async (
      width: number,
      props: Pick<Tabs.SelectorProps, "wrap"> = {},
    ): Promise<{ tabs: Element[]; names: Element[] }> => {
      const { getByRole } = await renderThemed(
        <div style={{ width }}>
          <Tabs.Frame initialValue={LABELS[0]}>
            <Tabs.Selector sizing="elastic" {...props}>
              {LABELS.map((label) => (
                <Tabs.Tab key={label} itemKey={label}>
                  <Text.Editable value={label} onChange={() => {}} overflow="fade" />
                </Tabs.Tab>
              ))}
            </Tabs.Selector>
          </Tabs.Frame>
        </div>,
      );
      const tabs = getByRole("tab").elements();
      const names = tabs.map((tab) => tab.querySelector(".lyra-text")!);
      return { tabs, names };
    };

    const cut = (names: Element[]): boolean[] =>
      names.map((name) => name.scrollWidth > name.clientWidth);

    it("should show every label in a strip with room", async () => {
      const { names } = await renderElastic(800);
      expect(cut(names)).toEqual([false, false, false]);
    });

    it("should cut the longest label of a full strip first", async () => {
      const { names } = await renderElastic(410);
      expect(cut(names)).toEqual([false, false, true]);
    });

    it("should change no width when a rename starts", async () => {
      const { tabs, names } = await renderElastic(410);
      const widths = (): string[] => tabs.map((tab) => computed(tab, "width"));
      const before = widths();
      await userEvent.dblClick(mustAt(names, 2));
      await expect
        .poll(() => mustAt(names, 2).getAttribute("contenteditable"))
        .toBe("true");
      expect(widths()).toEqual(before);
    });

    it("should break the rows of a wrapping strip by the full labels", async () => {
      const { tabs, names } = await renderElastic(380, { wrap: true });
      expect(cut(names)).toEqual([false, false, false]);
      const topOf = (i: number): number => mustAt(tabs, i).getBoundingClientRect().top;
      expect(topOf(2)).toBeGreaterThan(topOf(0));
    });
  });

  it("should ring a pill that takes a drag over its resting look", async () => {
    const { getByRole } = await renderThemed(
      <Tabs.Frame initialValue="selected">
        <Tabs.Selector variant="pill">
          <Tabs.Tab itemKey="selected" data-droppable>
            Selected
          </Tabs.Tab>
          <Tabs.Tab itemKey="light" data-droppable>
            Light
          </Tabs.Tab>
          <Tabs.Tab itemKey="strong" data-droppable data-drag-over>
            Strong
          </Tabs.Tab>
        </Tabs.Selector>
      </Tabs.Frame>,
    );
    const ring = (name: string): string =>
      computed(getByRole("tab", { name }).element(), "box-shadow");
    const light = resolve("var(--haul-border-color)");
    expect(ring("Selected")).toContain(light);
    expect(ring("Light")).toContain(light);
    expect(ring("Strong")).toContain(resolve("var(--haul-over-border-color)"));
    const pill = getByRole("tab", { name: "Light" }).element();
    expect(computed(pill, "border-top-color")).toBe(resolve("var(--pluto-gray-l5)"));
    expect(computed(pill, "background-color")).toBe(
      resolve("var(--pluto-gray-l4)", "background-color"),
    );
  });

  describe("text variant", () => {
    it("should draw no outline on a tab at rest", async () => {
      const { tab } = await renderTabs("text");
      expect(computed(tab("Tab B"), "box-shadow")).toBe("none");
    });

    it("should outline a selected tab with an inset l6 line", async () => {
      const { tab } = await renderTabs("text");
      const shadow = computed(tab("Tab A"), "box-shadow");
      expect(shadow).toContain("inset");
      expect(shadow).toContain(resolve("var(--pluto-gray-l6)"));
    });

    it("should draw the icon of a selected tab at l9", async () => {
      const { icon } = await renderTabs("text");
      expect(computed(icon("Tab A"), "color")).toBe(resolve("var(--pluto-gray-l9)"));
    });

    it("should draw a tab's icon at the small text size", async () => {
      const { icon } = await renderTabs("text");
      expect(computed(icon("Tab B"), "height")).toBe(
        resolve("var(--pluto-small-size)", "height"),
      );
    });
  });
});
