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
import { userEvent } from "vitest/browser";

import { Fact, Facts } from "@/ui/Facts";
import { Root } from "@/ui/Root";

const KEY = "0f2c6a7e-6b1a-4c1d-9c3e-1f1f0b7a2d11";

describe("Facts", () => {
  afterEach(cleanup);

  it("should show a cut key in full on hover", async () => {
    render(
      <Root>
        <div style={{ width: 200 }}>
          <Facts>
            <Fact label="Key" value={KEY} />
          </Facts>
        </div>
      </Root>,
    );
    const key = screen.getByText(KEY);
    expect(key.scrollWidth).toBeGreaterThan(key.clientWidth);
    await userEvent.hover(key);
    expect((await screen.findByRole("tooltip")).textContent).toBe(KEY);
  });
});
