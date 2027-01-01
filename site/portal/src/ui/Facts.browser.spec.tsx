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

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Fact, Facts } from "@/ui/Facts";
import { Root } from "@/ui/Root";

const KEY = "0f2c6a7e-6b1a-4c1d-9c3e-1f1f0b7a2d11";

describe("Facts", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it("should show a cut key in full on hover", () => {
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
    fireEvent.pointerOver(key);
    expect(screen.queryByRole("tooltip")).toBeNull();
    act(() => {
      vi.runOnlyPendingTimers();
    });
    expect(screen.getByRole("tooltip").textContent).toBe(KEY);
  });
});
