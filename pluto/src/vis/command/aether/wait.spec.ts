// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { command } from "@/vis/command/aether";

const NOTHING = { value: null, sends: 0, waits: false };

// setup returns a wait on a device that reports initial, with its phases in order.
const setup = <V extends number | string>(initial: V | null, precision?: number) => {
  const phases: command.WaitPhase[] = [];
  const wait: command.Wait<V> = new command.Wait<V>(() => phases.push(wait.phase));
  let sent: command.Sent<V> = NOTHING;
  let reported = initial;
  const update = (): void => wait.update(sent, reported, { precision });
  update();
  return {
    wait,
    phases,
    send: (value: V) => {
      sent = { value, sends: sent.sends + 1, waits: true };
      update();
    },
    // The channel holds value for the one that was sent.
    round: (value: V) => {
      sent = { ...sent, value };
      update();
    },
    release: () => {
      sent = { ...sent, waits: false };
      update();
    },
    report: (value: V | null) => {
      reported = value;
      update();
    },
  };
};

describe("command.Wait", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  describe("light", () => {
    it("should start after 0.2 seconds", () => {
      const s = setup<string>("shut");
      s.send("open");
      vi.advanceTimersByTime(199);
      expect(s.wait.phase).toBe("idle");
      vi.advanceTimersByTime(1);
      expect(s.wait.phase).toBe("waiting");
    });

    it("should never show for a device that responds before 0.2 seconds", () => {
      const s = setup<string>("shut");
      s.send("open");
      vi.advanceTimersByTime(150);
      s.report("open");
      vi.advanceTimersByTime(10_000);
      expect(s.phases).toEqual([]);
    });

    it("should stop when the device responds", () => {
      const s = setup<string>("shut");
      s.send("open");
      vi.advanceTimersByTime(2000);
      s.report("open");
      expect(s.wait.phase).toBe("idle");
      vi.advanceTimersByTime(10_000);
      expect(s.phases).toEqual(["waiting", "idle"]);
    });

    it("should stop 5 seconds after the send", () => {
      const s = setup<string>("shut");
      s.send("open");
      vi.advanceTimersByTime(4999);
      expect(s.wait.phase).toBe("waiting");
      vi.advanceTimersByTime(1);
      expect(s.wait.phase).toBe("unapplied");
    });

    it("should not show for a value that the device already reports", () => {
      const s = setup<string>("open");
      s.send("open");
      vi.advanceTimersByTime(10_000);
      expect(s.phases).toEqual([]);
    });

    it("should not show for a value that was sent before the first look", () => {
      const wait = new command.Wait<string>(() => {});
      wait.update({ value: "open", sends: 3, waits: true }, "shut");
      vi.advanceTimersByTime(10_000);
      expect(wait.phase).toBe("idle");
    });

    it("should go on without a gap for a second send, and last 5 seconds more", () => {
      const s = setup<string>("shut");
      s.send("open");
      vi.advanceTimersByTime(3000);
      s.send("half");
      vi.advanceTimersByTime(4999);
      expect(s.phases).toEqual(["waiting"]);
      vi.advanceTimersByTime(1);
      expect(s.phases).toEqual(["waiting", "unapplied"]);
    });

    it("should count 0.2 seconds from the last of two quick sends", () => {
      const s = setup<string>("shut");
      s.send("half");
      vi.advanceTimersByTime(150);
      s.send("open");
      vi.advanceTimersByTime(199);
      expect(s.wait.phase).toBe("idle");
      vi.advanceTimersByTime(1);
      expect(s.wait.phase).toBe("waiting");
    });

    it("should end once nothing can answer the value", () => {
      const s = setup<string>("shut");
      s.send("open");
      vi.advanceTimersByTime(1000);
      s.release();
      vi.advanceTimersByTime(10_000);
      expect(s.phases).toEqual(["waiting", "idle"]);
    });
  });

  describe("numbers", () => {
    it("should stop within 5% of the change", () => {
      const s = setup<number>(0);
      s.send(100);
      vi.advanceTimersByTime(1000);
      s.report(94);
      expect(s.wait.phase).toBe("waiting");
      s.report(95);
      expect(s.wait.phase).toBe("idle");
    });

    it("should not start again when a noisy number leaves the 5%", () => {
      const s = setup<number>(0);
      s.send(100);
      vi.advanceTimersByTime(1000);
      for (const noisy of [97, 92, 98, 90]) s.report(noisy);
      vi.advanceTimersByTime(10_000);
      expect(s.phases).toEqual(["waiting", "idle"]);
    });

    it("should wait for the number that the channel holds", () => {
      const s = setup<number>(0, 2);
      s.send(0.126);
      s.round(0.13);
      vi.advanceTimersByTime(1000);
      s.report(0.13);
      expect(s.wait.phase).toBe("idle");
    });
  });

  describe("unapplied", () => {
    it.each([
      ["does not move", 0],
      ["moves away", -40],
      ["only carries noise", 4],
    ])("should show after 5 seconds when the number %s", (_, reported) => {
      const s = setup<number>(0);
      s.send(100);
      vi.advanceTimersByTime(1000);
      s.report(reported);
      vi.advanceTimersByTime(4000);
      expect(s.phases).toEqual(["waiting", "unapplied"]);
    });

    it("should not show when the number is on its way", () => {
      const s = setup<number>(0);
      s.send(100);
      vi.advanceTimersByTime(1000);
      s.report(40);
      vi.advanceTimersByTime(10_000);
      expect(s.phases).toEqual(["waiting", "idle"]);
    });

    it("should show when noise left the number where it was", () => {
      const s = setup<number>(0);
      s.send(100);
      s.report(30);
      s.report(0);
      vi.advanceTimersByTime(5000);
      expect(s.wait.phase).toBe("unapplied");
    });

    it("should show when the device reports nothing", () => {
      const s = setup<string>(null);
      s.send("open");
      vi.advanceTimersByTime(5000);
      expect(s.wait.phase).toBe("unapplied");
    });

    it.each([
      ["stays there", 20, "unapplied"],
      ["moves on", 60, "idle"],
    ])(
      "should measure from the first number of a device that reports late and %s",
      (_, last, phase) => {
        const s = setup<number>(null);
        s.send(100);
        vi.advanceTimersByTime(1000);
        s.report(20);
        s.report(last);
        vi.advanceTimersByTime(4000);
        expect(s.wait.phase).toBe(phase);
      },
    );

    it("should go when the value arrives, and not before", () => {
      const s = setup<number>(0);
      s.send(100);
      vi.advanceTimersByTime(5000);
      s.report(50);
      expect(s.wait.phase).toBe("unapplied");
      s.report(99);
      expect(s.wait.phase).toBe("idle");
    });

    it("should go on the next send, which waits again", () => {
      const s = setup<string>("shut");
      s.send("open");
      vi.advanceTimersByTime(5000);
      s.send("open");
      expect(s.wait.phase).toBe("idle");
      vi.advanceTimersByTime(200);
      expect(s.wait.phase).toBe("waiting");
    });

    it("should go once nothing can answer the value", () => {
      const s = setup<string>("shut");
      s.send("open");
      vi.advanceTimersByTime(5000);
      s.release();
      expect(s.wait.phase).toBe("idle");
    });
  });

  it("should change nothing after it stops", () => {
    const s = setup<string>("shut");
    s.send("open");
    vi.advanceTimersByTime(1000);
    s.wait.stop();
    vi.advanceTimersByTime(10_000);
    expect(s.phases).toEqual(["waiting", "idle"]);
  });
});
