// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Command } from "@/vis/command";

const setup = (initial: number | null = 0) => {
  const { result, rerender } = renderHook(
    (props: Command.UseSentProps<number>) => Command.useSent(props),
    { initialProps: { reported: { a: initial }, lost: false, channels: [1, 2] } },
  );
  return {
    sent: () => result.current.sent,
    send: (value: number, key = "a") => act(() => result.current.record(key, value)),
    release: () => act(() => result.current.release()),
    report: (value: number | null, lost = false, channels = [1, 2]) =>
      rerender({ reported: { a: value }, lost, channels }),
  };
};

describe("Command.useSent", () => {
  it("should wait for nothing before a send", () => {
    const h = setup();
    h.report(1);
    expect(h.sent()).toEqual({ value: null, sends: 0, waits: false });
  });

  it("should count each send, also of one value", () => {
    const h = setup();
    h.send(1);
    h.send(1);
    expect(h.sent()).toEqual({ value: 1, sends: 2, waits: true });
  });

  it("should go on waiting when the channel reports the value", () => {
    const h = setup();
    h.send(1);
    h.report(1);
    expect(h.sent()).toEqual({ value: 1, sends: 1, waits: true });
  });

  it("should take the first report as the value that the channel holds", () => {
    const h = setup();
    h.send(1.26);
    h.report(1.3);
    expect(h.sent()).toEqual({ value: 1.3, sends: 1, waits: true });
  });

  it("should end when another command follows the value", () => {
    const h = setup();
    h.send(1);
    h.report(1);
    h.report(0);
    expect(h.sent().waits).toBe(false);
    h.report(1);
    expect(h.sent().waits).toBe(false);
  });

  it("should end when another command follows a value that the channel held", () => {
    const h = setup(1);
    h.send(1);
    h.report(0);
    expect(h.sent().waits).toBe(false);
  });

  it("should not take the report of the send before it as another command", () => {
    const h = setup();
    h.send(1);
    h.send(2);
    h.report(1);
    expect(h.sent()).toEqual({ value: 2, sends: 2, waits: true });
    h.report(2);
    expect(h.sent()).toEqual({ value: 2, sends: 2, waits: true });
  });

  it("should go on through its own quick sends of one value", () => {
    const h = setup();
    h.send(1);
    h.send(0);
    h.send(1);
    for (const value of [1, 0, 1]) h.report(value);
    expect(h.sent()).toEqual({ value: 1, sends: 3, waits: true });
  });

  it("should not take a second send of one value as a report to come", () => {
    const h = setup();
    h.send(1);
    h.send(1);
    h.report(1);
    h.report(0);
    expect(h.sent().waits).toBe(false);
  });

  it("should go on when an older command arrives before its own", () => {
    const h = setup(null);
    h.send(1);
    h.report(0);
    h.report(1);
    expect(h.sent()).toEqual({ value: 1, sends: 1, waits: true });
  });

  it("should end when another takes control, and not start again with it", () => {
    const h = setup();
    h.send(1);
    h.report(0, true);
    expect(h.sent().waits).toBe(false);
    h.report(0, false);
    expect(h.sent().waits).toBe(false);
  });

  it("should end on a release, until the next send", () => {
    const h = setup();
    h.release();
    expect(h.sent().waits).toBe(false);
    h.send(1);
    h.release();
    expect(h.sent()).toEqual({ value: 1, sends: 1, waits: false });
    h.send(1);
    expect(h.sent()).toEqual({ value: 1, sends: 2, waits: true });
  });

  it("should end when a channel of the control changes, until the next send", () => {
    const h = setup();
    h.send(1);
    h.report(0, false, [1, 2]);
    expect(h.sent().waits).toBe(true);
    h.report(0, false, [1, 3]);
    expect(h.sent().waits).toBe(false);
    h.report(0, false, [1, 2]);
    expect(h.sent().waits).toBe(false);
    h.send(1);
    expect(h.sent()).toEqual({ value: 1, sends: 2, waits: true });
  });

  it("should follow only the channel of the last send", () => {
    const h = setup();
    h.send(1, "b");
    h.report(5);
    expect(h.sent()).toEqual({ value: 1, sends: 1, waits: true });
  });
});
