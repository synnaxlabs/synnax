// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { sideGaps } from "@synnaxlabs/lyra/styletest";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { createPortal } from "react-dom";
import { describe, expect, it, onTestFinished } from "vitest";
import { page, server } from "vitest/browser";

import { RecordPage } from "@/platform/record-page";

interface PaneProps {
  width: number;
  height?: number;
  /** The height of the content of the page. */
  content: number;
}

const Pane = ({ width, height = 500, content }: PaneProps): ReactElement => (
  <div style={{ width, height }}>
    <RecordPage.Page itemKey="record" menu={() => null}>
      <div style={{ height: content }}>Content</div>
    </RecordPage.Page>
  </div>
);

const measure = () => {
  const content = screen.getByText("Content");
  const box = content.closest(".console-record-page__scroll");
  if (box == null) throw new Error("the page has no scroll box");
  return {
    ...sideGaps(content, box),
    scrolls: box.scrollHeight > box.clientHeight,
    overflows: box.scrollWidth > box.clientWidth,
  };
};

describe("RecordPage.Page", () => {
  it.each([400, 560, 800, 1400])(
    "should keep the place of its content when it starts to scroll at %i px wide",
    (width) => {
      const { rerender } = render(<Pane width={width} content={20} />);
      const short = measure();
      expect(short).toMatchObject({ scrolls: false, overflows: false });
      // Only WebKit shows a scroll bar here.
      if (server.browser === "webkit") expect(short.right).toBe(short.left);
      rerender(<Pane width={width} content={2000} />);
      expect(measure()).toEqual({ ...short, scrolls: true });
    },
  );

  it("should put less space above its content in a short pane", () => {
    const top = (): number => {
      const content = screen.getByText("Content");
      const box = content.closest(".console-record-page__scroll");
      if (box == null) throw new Error("the page has no scroll box");
      return content.getBoundingClientRect().top - box.getBoundingClientRect().top;
    };
    const { rerender } = render(<Pane width={1000} height={900} content={20} />);
    const tall = top();
    const { left } = measure();
    expect(tall).toBe(left);
    rerender(<Pane width={1000} height={400} content={20} />);
    expect(top()).toBeGreaterThan(0);
    expect(top()).toBeLessThan(tall);
    expect(measure().left).toBe(left);
  });

  it("should open its menu on a right click in the page, not in a dialog of it", () => {
    render(
      <RecordPage.Page
        itemKey="record"
        menu={({ keys }) => (
          <Menu.Menu>
            <Menu.Item itemKey="copy">Copy {keys.join()}</Menu.Item>
          </Menu.Menu>
        )}
      >
        Content
        {createPortal(<p>Dialog</p>, document.body)}
      </RecordPage.Page>,
    );
    fireEvent.contextMenu(screen.getByText("Dialog"));
    expect(screen.queryByRole("menuitem")).toBeNull();
    fireEvent.contextMenu(screen.getByText("Content"));
    expect(screen.getByRole("menuitem").textContent).toBe("Copy record");
  });

  it.each([
    { on: "a list item of the page", text: "Upload", copies: "Copy record" },
    { on: "a parent", text: "Campaign", copies: "Copy parent" },
    { on: "another record", text: "Task", copies: "Copy " },
  ])("should copy the right record on a right click on $on", ({ text, copies }) => {
    render(
      <RecordPage.Page
        itemKey="record"
        menu={({ keys }) => (
          <Menu.Menu>
            <Menu.Item itemKey="copy">Copy {keys.join()}</Menu.Item>
          </Menu.Menu>
        )}
      >
        <RecordPage.Crumb itemKey="parent" onClick={() => {}}>
          Campaign
        </RecordPage.Crumb>
        <List.Item<string> itemKey="upload">Upload</List.Item>
        <p className={Menu.CONTEXT_TARGET}>Task</p>
      </RecordPage.Page>,
    );
    fireEvent.contextMenu(screen.getByText(text));
    expect(screen.getByRole("menuitem").textContent).toBe(copies);
  });
});

describe("RecordPage.Header", () => {
  it.each([
    [420, true],
    [300, false],
  ])("should keep the parents beside the actions at %i px: %s", (width, beside) => {
    render(
      <div style={{ width, height: 500 }}>
        <RecordPage.Page itemKey="record" menu={() => null}>
          <RecordPage.Header crumbs={<span>Parent</span>} actions={<span>Plot</span>}>
            Name
          </RecordPage.Header>
        </RecordPage.Page>
      </div>,
    );
    const { bottom } = screen.getByText("Plot").getBoundingClientRect();
    expect(screen.getByText("Parent").getBoundingClientRect().top < bottom).toBe(
      beside,
    );
  });
});

describe("RecordPage.More", () => {
  it.each([
    ["show every item of a long menu", 800, false],
    ["scroll a long menu in a short window", 300, true],
  ])("should %s", async (_, height, scrolls) => {
    const { innerWidth, innerHeight } = window;
    onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
    await page.viewport(800, height);
    render(
      <RecordPage.More>
        <Menu.Menu>
          {Array.from({ length: 16 }, (_, i) => (
            <Menu.Item key={i} itemKey={`${i}`}>
              Item {i}
            </Menu.Item>
          ))}
        </Menu.Menu>
      </RecordPage.More>,
    );
    fireEvent.click(screen.getByRole("button", { name: "More" }));
    const menu = await screen.findByRole("dialog");
    expect(menu.scrollHeight > menu.clientHeight).toBe(scrolls);
    expect(getComputedStyle(menu).overflowY).toBe("auto");
    expect(menu.getBoundingClientRect().bottom).toBeLessThanOrEqual(height);
  });
});
