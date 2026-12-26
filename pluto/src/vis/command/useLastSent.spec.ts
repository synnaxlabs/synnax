// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ClockProvider } from "@synnaxlabs/lyra/hooks";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it } from "vitest";

import { Command } from "@/vis/command";

const setup = (initial: number | null = null) => {
  let now = TimeStamp.seconds(100);
  const clock = () => now;
  let renders = 0;
  const { result, rerender } = renderHook(
    (props: Command.UseLastSentProps) => {
      renders++;
      return Command.useLastSent(props);
    },
    {
      initialProps: { reported: { a: initial }, lost: false },
      wrapper: ({ children }) =>
        createElement(ClockProvider, { value: clock }, children),
    },
  );
  return {
    renders: () => renders,
    get: (key = "a") => result.current.get(key),
    send: (value: number) => act(() => result.current.record("a", value)),
    report: (value: number, lost = false) => rerender({ reported: { a: value }, lost }),
    wait: (span: TimeSpan) => {
      now = now.add(span);
    },
  };
};

describe("Command.useLastSent", () => {
  it("should return the reported command when nothing was sent", () => {
    const h = setup(1);
    expect(h.get()).toBe(1);
    expect(h.get("b")).toBeNull();
    h.report(0);
    expect(h.get()).toBe(0);
  });

  it("should return a sent value at once, for its own channel only", () => {
    const h = setup(0);
    h.send(1);
    expect(h.get()).toBe(1);
    expect(h.get("b")).toBeNull();
  });

  it("should render nothing for a sent value", () => {
    const h = setup(0);
    const before = h.renders();
    h.send(1);
    expect(h.renders()).toBe(before);
  });

  it("should follow the channel again once it reports the sent value", () => {
    const h = setup(0);
    h.send(1);
    h.report(1);
    h.report(0);
    expect(h.get()).toBe(0);
  });

  it("should keep the newest sent value while the channel reports an older one", () => {
    const h = setup(0);
    h.send(1);
    h.send(0);
    h.report(1);
    expect(h.get()).toBe(0);
  });

  it("should not take a value from before the send as its report", () => {
    const h = setup(1);
    h.send(0);
    h.send(1);
    h.report(1);
    h.report(0);
    expect(h.get()).toBe(1);
  });

  it("should end a sent value that no report confirms after 5 seconds", () => {
    const h = setup(0);
    h.send(1);
    h.wait(TimeSpan.milliseconds(4999));
    expect(h.get()).toBe(1);
    h.wait(TimeSpan.milliseconds(1));
    expect(h.get()).toBe(0);
  });

  it("should end a sent value when another takes control", () => {
    const h = setup(0);
    h.send(1);
    h.report(0, true);
    expect(h.get()).toBe(0);
  });
});
