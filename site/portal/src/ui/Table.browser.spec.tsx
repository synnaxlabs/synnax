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

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Row, Table } from "@/ui/Table";

const COLUMNS = "1fr 1fr";

describe("Table", () => {
  afterEach(cleanup);

  it("should keep a row off the edge of its panel on a phone", async () => {
    await page.viewport(390, 844);
    render(
      <Table columns={COLUMNS} head={["Name", "Members"]}>
        <Row columns={COLUMNS}>
          <span>Acme</span>
        </Row>
      </Table>,
    );
    const text = screen.getByText("Acme").getBoundingClientRect();
    const panel = document.querySelector(".portal-list")?.getBoundingClientRect();
    expect(text.left - (panel?.left ?? 0)).toBeGreaterThan(8);
  });
});
