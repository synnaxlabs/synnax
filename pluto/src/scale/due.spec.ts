// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Telem } from "@synnaxlabs/lyra/telem";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Scale } from "@/scale";

describe("Scale.useDue", () => {
  it("should return null for a scale with no due date", () => {
    expect(
      renderHook(() => Scale.useDue({ due: undefined })).result.current,
    ).toBeNull();
  });

  it("should not be overdue before the date", () => {
    const due = TimeStamp.now().add(TimeSpan.days(2));
    const { result } = renderHook(() => Scale.useDue({ due }));
    expect(result.current?.overdue).toBe(false);
  });

  it("should not be overdue on the date", () => {
    vi.useFakeTimers({ now: new Date(2026, 6, 15, 12) });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const due = Telem.Text.toUTCDay(TimeStamp.now());
    const { result } = renderHook(() => Scale.useDue({ due }));
    expect(result.current?.overdue).toBe(false);
  });

  it("should be overdue after the date", () => {
    const due = TimeStamp.now().sub(TimeSpan.days(2));
    const { result } = renderHook(() => Scale.useDue({ due }));
    expect(result.current?.overdue).toBe(true);
  });

  it("should name the day of the date", () => {
    const due = new TimeStamp("2027-03-03T00:00:00Z");
    const { result } = renderHook(() => Scale.useDue({ due }));
    expect(result.current?.date).toBe("Mar 3, 2027");
  });
});
