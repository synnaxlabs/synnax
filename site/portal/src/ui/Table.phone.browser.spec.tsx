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

import { Text } from "@synnaxlabs/lyra/text";
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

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
