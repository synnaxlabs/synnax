// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Command } from "@/vis/command";

const NOTHING = { value: null, sends: 0, waits: false };
const SENT = { value: "open", sends: 1, waits: true };

const setup = (initialProps: Partial<Command.UseWaitProps<string>> = {}) => {
  let props = { sent: NOTHING, reports: true, reported: "shut", ...initialProps };
  const { result, rerender, unmount } = renderHook(
    (p: Command.UseWaitProps<string>) => Command.useWait(p),
    { initialProps: props },
  );
  return {
    unmount,
    phase: () => result.current,
    update: (next: Partial<Command.UseWaitProps<string>>) => {
      props = { ...props, ...next } as typeof props;
      rerender(props);
    },
    advance: (ms: number): void =>
      act(() => {
        vi.advanceTimersByTime(ms);
      }),
  };
};

describe("Command.useWait", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("should wait for a sent value until the device reports it", () => {
    const h = setup();
    h.update({ sent: SENT });
    expect(h.phase()).toBe("idle");
    h.advance(200);
    expect(h.phase()).toBe("waiting");
    h.update({ reported: "open" });
    expect(h.phase()).toBe("idle");
  });

  it("should say that a device did not respond, until it does", () => {
    const h = setup();
    h.update({ sent: SENT });
    h.advance(5000);
    expect(h.phase()).toBe("unapplied");
    h.update({ reported: "open" });
    expect(h.phase()).toBe("idle");
  });

  it("should wait for nothing when the control reads no state", () => {
    const h = setup({ reports: false });
    h.update({ sent: SENT });
    h.advance(10_000);
    expect(h.phase()).toBe("idle");
  });

  it("should know nothing of a value that was sent before it mounted", () => {
    const h = setup({ sent: SENT });
    h.advance(10_000);
    expect(h.phase()).toBe("idle");
  });

  it("should leave no timer after it unmounts", () => {
    const h = setup();
    h.update({ sent: SENT });
    h.unmount();
    expect(vi.getTimerCount()).toBe(0);
  });
});
