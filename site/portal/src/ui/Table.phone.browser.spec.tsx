// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";
import "@/styles/portal.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Panel } from "@/ui/Panel";
import { Row, Table } from "@/ui/Table";

const COLUMNS = "2fr 1fr 1fr 1fr 1fr 3rem";

const TABLE: ReactElement = (
  <Table
    columns={COLUMNS}
    head={["Machine", "Status", "First seen", "Last seen", "Released", ""]}
  >
    <Row columns={COLUMNS} href="/licenses/1">
      <Text.Text>Rig</Text.Text>
      <Text.Text className="portal-list__self-evident">Active</Text.Text>
      <Text.Text>2026-01-02</Text.Text>
      <Text.Text>2026-03-04</Text.Text>
      <Text.Text />
    </Row>
  </Table>
);

const shown = (text: string): HTMLElement[] =>
  screen.queryAllByText(text).filter((el) => el.checkVisibility());

describe("Table", () => {
  afterEach(cleanup);

  describe("on a phone", () => {
    it("should name each value that its row does not explain, and name it once", async () => {
      await page.viewport(390, 844);
      render(TABLE);
      expect(screen.getByRole("link").getAttribute("href")).toBe("/licenses/1");
      expect(
        screen.queryByRole("link", {
          name: "Rig Active First seen 2026-01-02 Last seen 2026-03-04",
        }),
      ).not.toBeNull();
      expect(shown("First seen")).toHaveLength(1);
      expect(shown("Machine")).toHaveLength(0);
    });

    it("should put the name of a value before it on one line", async () => {
      await page.viewport(390, 844);
      render(TABLE);
      const name = shown("Last seen")[0].getBoundingClientRect();
      const value = screen.getByText("2026-03-04").getBoundingClientRect();
      expect(name.right).toBeLessThanOrEqual(value.left);
      expect(name.top).toBeLessThan(value.bottom);
      expect(value.top).toBeLessThan(name.bottom);
    });
  });

  describe("the space around a row on a phone", () => {
    const box = (el: Element | null): DOMRect => {
      if (el == null) throw new Error("no element");
      return el.getBoundingClientRect();
    };
    const LONG = "a.very.long.address.that.does.not.fit@mail.example.com";
    const COLUMNS = "2fr 1fr 1fr 3rem";
    const HEAD = ["Machine", "First seen", "Status", ""];

    const renderRows = async (width: number): Promise<HTMLElement[]> => {
      await page.viewport(width, 844);
      render(
        <Table columns={COLUMNS} head={HEAD}>
          {["/licenses/1", undefined].map((href) => (
            <Row key={href ?? "plain"} columns={COLUMNS} href={href}>
              <Text.Text overflow="fade">{LONG}</Text.Text>
              <Text.Text>2026-01-02</Text.Text>
              <Text.Text className="portal-list__self-evident">Active</Text.Text>
              {href == null && (
                <Flex.Box justify="end" className="portal-list__actions">
                  <Button.Button variant="text" size="small">
                    Log out
                  </Button.Button>
                </Flex.Box>
              )}
            </Row>
          ))}
        </Table>,
      );
      return [
        ...document.querySelectorAll<HTMLElement>(
          ".portal-list__row:not(.portal-list__head)",
        ),
      ];
    };

    it.each([320, 390, 800])(
      "should inset the content as other cards do at %i px",
      async (width) => {
        render(<Panel className="portal-facts" />);
        const facts = document.querySelector(".portal-facts");
        if (facts == null) throw new Error("no card");
        const inset = parseFloat(getComputedStyle(facts).paddingLeft);
        const [link, plain] = await renderRows(width);
        for (const row of [link, plain])
          expect(box(row.firstElementChild).left - box(row).left).toBeCloseTo(inset, 0);
        const action = screen.getByRole("button", { name: "Log out" });
        const label =
          box(action).right - parseFloat(getComputedStyle(action).paddingRight);
        expect(box(plain).right - label).toBeCloseTo(inset, 0);
        const caret = box(link.querySelector(".portal-list__caret"));
        expect(box(link).right - caret.right).toBeCloseTo(inset, 0);
      },
    );

    it("should leave the same space above the first line and below the last", async () => {
      const [link, plain] = await renderRows(390);
      const above = box(link.firstElementChild).top - box(link).top;
      const last = box(screen.getAllByText("2026-01-02")[0]);
      expect(Math.abs(box(link).bottom - last.bottom - above)).toBeLessThanOrEqual(1);
      expect(box(plain).top).toBeCloseTo(box(link).bottom, 0);
    });

    it("should center the arrow at the right, clear of a long value", async () => {
      const [link] = await renderRows(320);
      const caret = box(link.querySelector(".portal-list__caret"));
      const row = box(link);
      const middle = (r: DOMRect): number => (r.top + r.bottom) / 2;
      expect(Math.abs(middle(caret) - middle(row))).toBeLessThanOrEqual(1);
      const text = document.createRange();
      text.selectNodeContents(screen.getAllByText(LONG)[0]);
      const lines = [...text.getClientRects()];
      expect(lines.length).toBeGreaterThan(1);
      for (const line of lines) expect(line.right).toBeLessThanOrEqual(caret.left);
    });

    it("should draw a line between rows, and none above the first", async () => {
      const [first, second] = await renderRows(390);
      expect(getComputedStyle(first).borderTopWidth).toBe("0px");
      expect(getComputedStyle(second).borderTopWidth).not.toBe("0px");
    });

    it("should show a value that explains itself above the named values", async () => {
      await renderRows(390);
      const tag = box(screen.getAllByText("Active")[0]);
      expect(tag.top).toBeGreaterThan(box(screen.getAllByText(LONG)[0]).top);
      expect(tag.bottom).toBeLessThanOrEqual(
        box(screen.getAllByText("2026-01-02")[0]).top,
      );
    });
  });

  it.each([undefined, "/licenses/1"])(
    "should give the names on a phone the size of small text in a row with href %s",
    async (href) => {
      await page.viewport(390, 844);
      render(
        <>
          <Text.Text level="small">Small</Text.Text>
          <Table columns="1fr 1fr" head={["Machine", "First seen"]}>
            <Row columns="1fr 1fr" href={href}>
              <Text.Text>Rig</Text.Text>
              <Text.Text>2026-01-02</Text.Text>
            </Row>
          </Table>
        </>,
      );
      const { fontSize } = getComputedStyle(shown("First seen")[0]);
      expect(fontSize).toBe(getComputedStyle(screen.getByText("Small")).fontSize);
    },
  );

  describe("on a computer", () => {
    it("should name each column once, above its values", async () => {
      await page.viewport(1280, 800);
      render(TABLE);
      const names = shown("First seen");
      expect(names).toHaveLength(1);
      const value = screen.getByText("2026-01-02").getBoundingClientRect();
      expect(names[0].getBoundingClientRect().left).toBe(value.left);
      expect(
        screen.queryByRole("link", { name: "Rig Active 2026-01-02 2026-03-04" }),
      ).not.toBeNull();
    });
  });
});
