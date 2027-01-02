// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { runtime } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished } from "vitest";
import { commands, server, userEvent } from "vitest/browser";

import { Haul } from "@/haul";
import { List } from "@/list";
import { Portal } from "@/portal";
import { Shortcut } from "@/shortcut";
import {
  computed,
  dropHighlight,
  renderThemed,
  resolve,
  sideGaps,
  withScrollbars,
} from "@/styletest";

const SELECTED = new Set(["2", "3"]);
const DRAGGED_OVER = "4";

const renderList = async (): Promise<(key: string) => Element> => {
  const { getByText } = await renderThemed(
    <Haul.Provider>
      <List.Frame data={["1", "2", "3", "4"]}>
        <List.Scroll>
          <List.Items>
            {({ key, ...rest }: List.ItemProps<string>) => (
              <List.Item
                key={key}
                {...rest}
                selected={SELECTED.has(rest.itemKey)}
                draggingOver={rest.itemKey === DRAGGED_OVER}
              >
                {key}
              </List.Item>
            )}
          </List.Items>
        </List.Scroll>
      </List.Frame>
    </Haul.Provider>,
  );
  return (key) => getByText(key, { exact: true }).element();
};

const radius = (el: Element, corner: string): string =>
  computed(el, `border-${corner}-radius`);

describe("List", () => {
  it("should fill a selected row with the list selection tier", async () => {
    const row = await renderList();
    expect(computed(row("2"), "background-color")).toBe(
      resolve("var(--pluto-selected-list-bg)"),
    );
    expect(computed(row("2"), "color")).toBe(resolve("var(--pluto-text-color)"));
  });

  it("should leave an unselected row clear until hovered", async () => {
    const row = await renderList();
    expect(computed(row("1"), "background-color")).toBe(resolve("transparent"));
    await userEvent.hover(row("1"));
    expect(computed(row("1"), "background-color")).toBe(
      resolve("var(--pluto-fill-hover)"),
    );
  });

  describe("shortcut keys", () => {
    const keyGap = async (os: runtime.OS): Promise<string> => {
      await renderThemed(
        <List.Frame data={["save"]}>
          <List.Scroll>
            <List.Items>
              {({ key, ...rest }: List.ItemProps<string>) => (
                <List.Item key={key} {...rest}>
                  <Shortcut.Text binding={Shortcut.parse("Alt+S")} os={os} />
                </List.Item>
              )}
            </List.Items>
          </List.Scroll>
        </List.Frame>,
      );
      const keys = document.querySelector(".lyra-shortcut__keys");
      if (keys == null) throw new Error("the row shows no keys");
      return computed(keys, "column-gap");
    };

    it("should keep spelled out keys apart on Windows", async () => {
      expect(await keyGap("Windows")).toBe(resolve("0.5rem", "column-gap"));
    });

    it("should show glyphs as one unit on macOS", async () => {
      expect(await keyGap("macOS")).toBe("0px");
    });
  });

  describe("scroll bar", () => {
    interface TallListProps {
      count: number;
    }

    const TallList = ({ count }: TallListProps): ReactElement => (
      <div style={{ height: 120 }}>
        <List.Frame data={Array.from({ length: count }, (_, i) => `Item ${i}`)}>
          <List.Scroll full="y">
            <List.Items>
              {({ key, ...rest }: List.ItemProps<string>) => (
                <List.Item key={key} {...rest}>
                  {rest.itemKey}
                </List.Item>
              )}
            </List.Items>
          </List.Scroll>
        </List.Frame>
      </div>
    );

    const measure = () => {
      const box = document.querySelector(".lyra-list__scroll");
      const item = document.querySelector(".lyra-list__item");
      if (box == null || item == null) throw new Error("the list shows no items");
      return {
        ...sideGaps(item, box),
        scrolls: box.scrollHeight > box.clientHeight,
        overflows: box.scrollWidth > box.clientWidth,
      };
    };

    it("should keep the place of its items when the list starts to scroll", async () => {
      await withScrollbars(async () => {
        const { rerender } = await renderThemed(<TallList count={1} />);
        const short = measure();
        expect(short.scrolls).toBe(false);
        await rerender(<TallList count={30} />);
        expect(measure()).toEqual({ ...short, scrolls: true });
        expect(short.overflows).toBe(false);
      });
    });

    it.runIf(server.browser === "webkit")(
      "should inset its items by the same room on both sides",
      async () => {
        await withScrollbars(async () => {
          await renderThemed(<TallList count={30} />);
          const { left, right } = measure();
          expect(left).toBeGreaterThan(0);
          expect(right).toBe(left);
        });
      },
    );
  });

  it("should merge contiguous selected rows into one box", async () => {
    const row = await renderList();
    const rounded = resolve(
      "var(--pluto-border-radius-small)",
      "border-top-left-radius",
    );
    expect(radius(row("2"), "top-left")).toBe(rounded);
    expect(radius(row("2"), "bottom-left")).toBe("0px");
    expect(radius(row("3"), "top-left")).toBe("0px");
    expect(radius(row("3"), "bottom-left")).toBe(rounded);
  });

  it("should show the strong drop highlight on the row under a drag", async () => {
    const row = await renderList();
    expect(dropHighlight(row(DRAGGED_OVER))).toBe("strong");
    expect(dropHighlight(row("1"))).toBe("none");
  });

  it("should not outline the row under a drag", async () => {
    const row = await renderList();
    expect(computed(row(DRAGGED_OVER), "outline-style")).toBe("none");
  });

  describe("Columns", () => {
    const COLUMNS: List.Column[] = [
      { name: "Type", width: "60rem" },
      { name: "Channel", width: "minmax(20rem, 1fr)" },
    ];

    const renderColumns = async (): Promise<(text: string) => Element> => {
      const { getByText } = await renderThemed(
        <div style={{ width: "40rem" }}>
          <List.Columns columns={COLUMNS}>
            <List.Headings />
            <List.Frame data={["1"]}>
              <List.Scroll>
                <List.Items>
                  {({ key, ...rest }: List.ItemProps<string>) => (
                    <List.Item key={key} {...rest}>
                      <List.Cells>
                        <List.Cell>type-{key}</List.Cell>
                        <List.Cell>channel-{key}</List.Cell>
                      </List.Cells>
                    </List.Item>
                  )}
                </List.Items>
              </List.Scroll>
            </List.Frame>
          </List.Columns>
        </div>,
      );
      return (text) => getByText(text, { exact: true }).element();
    };

    const left = (el: Element): number => el.getBoundingClientRect().left;

    it("should keep each heading over its column when scrolled to the end", async () => {
      const find = await renderColumns();
      const scroll = find("channel-1").closest(".lyra-list__scroll")!;
      const headings = find("Channel").closest(".lyra-list__headings")!;
      scroll.scrollLeft = scroll.scrollWidth;
      headings.scrollLeft = scroll.scrollLeft;
      expect(scroll.scrollLeft).toBeGreaterThan(0);
      expect(left(find("Channel"))).toBeCloseTo(left(find("channel-1")), 0);
    });

    it("should grow an item to hold every column", async () => {
      const item = (await renderColumns())("type-1").closest(".lyra-list__item")!;
      const cells = item.querySelector(".lyra-list__cells")!;
      expect(cells.getBoundingClientRect().right).toBeLessThanOrEqual(
        item.getBoundingClientRect().right,
      );
    });
  });
});

describe("static", () => {
  const DATA = Array.from({ length: 50 }, (_, i) => `item-${i}`);

  it("should show the item that scrollToIndex jumps to", async () => {
    // Under Reduce motion the jump lands at once.
    await commands.emulateReducedMotion(true);
    onTestFinished(() => commands.emulateReducedMotion(false));
    let scrollToIndex: ((index: number) => void) | undefined;
    const Capture = () => {
      ({ scrollToIndex } = List.useScroller());
      return null;
    };
    await renderThemed(
      <div id="host" style={{ height: 200, display: "flex" }}>
        <List.Frame data={DATA} itemHeight={30}>
          <Capture />
          <List.Scroll>
            <List.Items>
              {({ key, ...rest }: List.ItemProps<string>) => (
                <List.Item key={key} {...rest} id={rest.itemKey}>
                  {key}
                </List.Item>
              )}
            </List.Items>
          </List.Scroll>
        </List.Frame>
      </div>,
    );
    const scroll = document.querySelector(".lyra-list__scroll")!;
    scrollToIndex?.(30);
    const box = scroll.getBoundingClientRect();
    const item = document.getElementById("item-30")!.getBoundingClientRect();
    expect(item.bottom).toBeLessThanOrEqual(box.bottom);
    expect(item.top).toBeGreaterThanOrEqual(box.top);
  });
});

describe("virtual", () => {
  const DATA = Array.from({ length: 200 }, (_, i) => `item-${i}`);

  const frames = async (count: number): Promise<void> => {
    for (let i = 0; i < count; i++)
      await new Promise((resolve) => requestAnimationFrame(resolve));
  };

  it("should render the top items after it leaves the document and returns", async () => {
    await renderThemed(
      <div id="host" style={{ height: 200, display: "flex" }}>
        <List.Frame data={DATA} virtual itemHeight={30}>
          <List.Scroll>
            <List.Items>
              {({ key, ...rest }: List.ItemProps<string>) => (
                <List.Item key={key} {...rest} id={rest.itemKey}>
                  {key}
                </List.Item>
              )}
            </List.Items>
          </List.Scroll>
        </List.Frame>
      </div>,
    );
    const host = document.getElementById("host")!;
    host.querySelector(".lyra-list__scroll")!.scrollTop = 3000;
    await expect.poll(() => document.getElementById("item-0")).toBeNull();
    // Past the delay after which the virtualizer reads the offset once more.
    await new Promise((resolve) => setTimeout(resolve, 300));
    const parent = host.parentElement!;
    host.remove();
    await frames(3);
    parent.append(host);
    await expect.poll(() => document.getElementById("item-0")).not.toBeNull();
  });

  describe("in a tab that hides and shows", () => {
    interface TabProps {
      shown: boolean;
      data: string[];
    }

    const Tab = ({ shown, data }: TabProps): ReactElement => (
      <Portal.Context>
        <Portal.In itemKey="tab">
          <List.Frame data={data} virtual itemHeight={40}>
            <List.Scroll full="y">
              <List.Items>
                {({ key, ...rest }: List.ItemProps<string>) => (
                  <List.Item key={key} {...rest}>
                    {rest.itemKey}
                  </List.Item>
                )}
              </List.Items>
            </List.Scroll>
          </List.Frame>
        </Portal.In>
        {shown && <Portal.Out itemKey="tab" style={{ height: 600 }} />}
      </Portal.Context>
    );

    const keysOf = (count: number): string[] =>
      Array.from({ length: count }, (_, i) => `item-${i}`);

    const scroller = (): HTMLElement => {
      const el = document.querySelector<HTMLElement>(".lyra-list__scroll");
      if (el == null) throw new Error("the list is not on the page");
      return el;
    };

    /** @returns the items in view from top to bottom, and the scroll position. */
    const inView = () => {
      const box = scroller().getBoundingClientRect();
      const items = Array.from(document.querySelectorAll(".lyra-list__item"))
        .map((el) => ({ el, box: el.getBoundingClientRect() }))
        .filter((i) => i.box.bottom > box.top && i.box.top < box.bottom)
        .sort((a, b) => a.box.top - b.box.top)
        .map(({ el }) => el.textContent);
      return { items, top: scroller().scrollTop };
    };

    const renderScrolled = async (count: number) => {
      const c = render(<Tab shown data={keysOf(count)} />);
      await frames(3);
      scroller().scrollTop = 6000;
      await expect.poll(() => inView().items.length).toBeGreaterThan(14);
      await frames(3);
      return c;
    };

    it.each([
      ["stays the same", 300],
      ["grows by a page", 400],
    ])("should show the same items at once when its data %s", async (_, count) => {
      const { rerender } = await renderScrolled(300);
      const before = inView();
      rerender(<Tab shown={false} data={keysOf(300)} />);
      await frames(5);
      rerender(<Tab shown={false} data={keysOf(count)} />);
      await frames(5);
      rerender(<Tab shown data={keysOf(count)} />);
      // The second frame starts once the first has painted.
      await frames(2);
      expect(inView()).toEqual(before);
    });

    it("should show its last items when its data shrinks while hidden", async () => {
      const { rerender } = await renderScrolled(300);
      rerender(<Tab shown={false} data={keysOf(300)} />);
      await frames(5);
      rerender(<Tab shown={false} data={keysOf(50)} />);
      await frames(5);
      rerender(<Tab shown data={keysOf(50)} />);
      await expect.poll(() => inView().items.at(-1)).toBe("item-49");
      expect(inView().items.length).toBeGreaterThan(14);
    });
  });
});
