// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { sideGaps } from "@synnaxlabs/lyra/styletest";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { type FC, lazy } from "react";
import { afterEach, assert, beforeEach, describe, expect, it, vi } from "vitest";

import { Page } from "@/platform/page";
import { Session } from "@/session";
import { renderWithConsole, stubWidth, type Width } from "@/testutil";

const createSection = (name: string, visible = true): Page.Section => ({
  key: name.toLowerCase(),
  name,
  icon: <Icon.Settings />,
  Content: () => <p>{`${name} page`}</p>,
  useVisible: () => visible,
});

const RAIL = "console-page__nav--rail";

describe("Page.Frame", () => {
  let width: Width;

  beforeEach(() => {
    width = stubWidth("console-page", 1200);
  });

  afterEach(() => width.restore());

  it("should show the page of the section the user selects", async () => {
    const groups: Page.Group[] = [
      {
        key: "first",
        name: "First",
        sections: [createSection("Alpha"), createSection("Beta")],
      },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    expect(screen.getByText("Alpha page")).toBeTruthy();
    fireEvent.click(screen.getByRole("menuitem", { name: "Beta" }));
    expect(screen.getByText("Beta page")).toBeTruthy();
    expect(screen.queryByText("Alpha page")).toBeNull();
  });

  it("should head the page with the name and icon of its section", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    const heading = screen.getByRole("heading", { name: "Alpha" });
    expect(heading.querySelector("svg")).not.toBeNull();
  });

  it("should give a section the whole page, with its actions at the end of the title line", async () => {
    const sections: Page.Section[] = [
      createSection("Alpha"),
      { ...createSection("Beta"), fills: true, Actions: () => <button>Add</button> },
    ];
    await renderWithConsole(
      <div style={{ width: 2000, height: 800, display: "flex" }}>
        <Page.Frame
          page="settings"
          name="Settings"
          groups={[{ key: "first", name: "First", sections }]}
        />
      </div>,
    );
    const widthOf = (heading: string): number => {
      const line = screen.getByRole("heading", { name: heading }).parentElement;
      assert(line != null);
      return line.offsetWidth;
    };
    const narrow = widthOf("Alpha");
    expect(screen.queryByRole("button", { name: "Add" })).toBeNull();
    fireEvent.click(screen.getByRole("menuitem", { name: "Beta" }));
    expect(widthOf("Beta")).toBeGreaterThan(narrow);
    const line = screen.getByRole("heading", { name: "Beta" }).parentElement;
    const action = screen.getByRole("button", { name: "Add" });
    expect(action.parentElement).toBe(line);
    expect(line?.lastElementChild).toBe(action);
  });

  it("should hide the sections the user cannot use and the groups left empty", async () => {
    const groups: Page.Group[] = [
      {
        key: "first",
        name: "First",
        sections: [createSection("Hidden", false), createSection("Shown")],
      },
      { key: "second", name: "Second", sections: [createSection("Gone", false)] },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    expect(screen.getByText("Shown page")).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: "Hidden" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Gone" })).toBeNull();
    expect(screen.queryByText("Second")).toBeNull();
  });

  it("should show the section the window showed last when it opens again", async () => {
    const groups: Page.Group[] = [
      {
        key: "first",
        name: "First",
        sections: [createSection("Alpha"), createSection("Beta")],
      },
    ];
    const { store, unmount } = await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    fireEvent.click(screen.getByRole("menuitem", { name: "Beta" }));
    unmount();
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
      { store },
    );
    expect(screen.getByText("Beta page")).toBeTruthy();
  });

  it("should show the first section when the user cannot use the last one", async () => {
    const groups: Page.Group[] = [
      {
        key: "first",
        name: "First",
        sections: [createSection("Shown"), createSection("Hidden", false)],
      },
    ];
    const { store, unmount } = await renderWithConsole(<p />);
    store.dispatch(Session.Nav.selectSection({ page: "settings", section: "hidden" }));
    unmount();
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
      { store },
    );
    expect(screen.getByText("Shown page")).toBeTruthy();
  });

  it("should show only the icons of the sections in a narrow pane", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    const nav = screen.getByRole("navigation", { name: "Settings" });
    expect(nav.classList.contains(RAIL)).toBe(false);
    width.set(600);
    expect(nav.classList.contains(RAIL)).toBe(true);
    width.set(1200);
    expect(nav.classList.contains(RAIL)).toBe(false);
  });

  it("should draw a divider in the icon list only between groups", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
      { key: "second", name: "Second", sections: [createSection("Beta")] },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    width.set(600);
    const divider = (section: string): string => {
      const group = screen
        .getByRole("menuitem", { name: section })
        .closest(".console-page__nav-group");
      if (group == null) throw new Error(`expected a group around ${section}`);
      return getComputedStyle(group, "::before").borderTopStyle;
    };
    expect(divider("Alpha")).toEqual("none");
    expect(divider("Beta")).toEqual("solid");
  });

  it("should keep the names of the sections while its tab is hidden", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    const nav = screen.getByRole("navigation", { name: "Settings" });
    width.set(0);
    expect(nav.classList.contains(RAIL)).toBe(false);
  });

  it("should collapse the section list to its icons and expand it again", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    const nav = screen.getByRole("navigation", { name: "Settings" });
    fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));
    expect(nav.classList.contains(RAIL)).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Expand sidebar" }));
    expect(nav.classList.contains(RAIL)).toBe(false);
  });

  it("should hide the collapse button in a narrow pane", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    expect(screen.getByRole("button", { name: "Collapse sidebar" })).toBeTruthy();
    width.set(600);
    expect(screen.queryByRole("button", { name: "Collapse sidebar" })).toBeNull();
  });

  it("should go back when the user clicks the back button", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
    ];
    const onClick = vi.fn();
    await renderWithConsole(
      <Page.Frame
        page="settings"
        name="Settings"
        groups={groups}
        back={{ name: "Projects", onClick }}
      />,
    );
    const nav = screen.getByRole("navigation", { name: "Settings" });
    fireEvent.click(within(nav).getByRole("button", { name: "Projects" }));
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("should name the back button in its tooltip in a narrow pane", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
    ];
    await renderWithConsole(
      <Page.Frame
        page="settings"
        name="Settings"
        groups={groups}
        back={{ name: "Projects", onClick: vi.fn() }}
      />,
    );
    width.set(600);
    fireEvent.pointerOver(screen.getByRole("button", { name: "Projects" }), {
      pointerType: "mouse",
    });
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText("Projects")).toBeTruthy();
  });

  it("should name each icon of a narrow section list in its tooltip", async () => {
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createSection("Alpha")] },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    width.set(600);
    fireEvent.pointerOver(screen.getByRole("menuitem", { name: "Alpha" }), {
      pointerType: "mouse",
    });
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText("Alpha")).toBeTruthy();
  });

  it("should show the page and its heading while the content of a section loads", async () => {
    let resolve: (content: { default: FC }) => void = () => {};
    const Content = lazy(
      async () =>
        await new Promise<{ default: FC }>((r) => {
          resolve = r;
        }),
    );
    const groups: Page.Group[] = [
      {
        key: "first",
        name: "First",
        sections: [{ ...createSection("Alpha"), Content }],
      },
    ];
    await renderWithConsole(
      <Page.Frame page="settings" name="Settings" groups={groups} />,
    );
    expect(screen.getByRole("heading", { name: "Alpha" })).toBeTruthy();
    expect(screen.getByRole("menuitem", { name: "Alpha" })).toBeTruthy();
    await act(async () => resolve({ default: () => <p>Alpha page</p> }));
    expect(await screen.findByText("Alpha page")).toBeTruthy();
  });
});

// The width of a stubbed element is not real, so this group stubs none.
describe("Page.Frame scroll bar", () => {
  it("should keep the place of a page when it starts to scroll", async () => {
    const createTall = (name: string, height: number): Page.Section => ({
      ...createSection(name),
      Content: () => <p style={{ height, flexShrink: 0 }}>{`${name} page`}</p>,
    });
    const groups: Page.Group[] = [
      { key: "first", name: "First", sections: [createTall("Short", 20)] },
      { key: "second", name: "Second", sections: [createTall("Tall", 3000)] },
    ];
    await renderWithConsole(
      <div style={{ display: "flex", width: 900, height: 600 }}>
        <Page.Frame page="settings" name="Settings" groups={groups} />
      </div>,
    );
    const measure = (name: string) => {
      const content = screen.getByText(`${name} page`);
      const box = content.closest(".console-page__section");
      if (box == null) throw new Error("the page has no scroll box");
      return {
        ...sideGaps(content, box),
        scrolls: box.scrollHeight > box.clientHeight,
        overflows: box.scrollWidth > box.clientWidth,
      };
    };
    const short = measure("Short");
    expect(short).toMatchObject({ scrolls: false, overflows: false });
    expect(short.right).toBe(short.left);
    fireEvent.click(screen.getByRole("menuitem", { name: "Tall" }));
    expect(measure("Tall")).toEqual({ ...short, scrolls: true });
  });
});
