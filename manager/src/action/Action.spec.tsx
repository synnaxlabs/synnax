// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Action } from "@/action";
import type { Core } from "@/core";
import { Native } from "@/native";
import { pretend, pretendSnapshot } from "@/native/testutil";

const renderAction = <R,>(
  useAction: () => R,
  snapshot: Core.Snapshot,
  overrides: Partial<Native.Bridge> = {},
) => {
  let setCore: (snapshot: Core.Snapshot) => void = () => {};
  const bridge = pretend(snapshot, {
    watchCore: (onChange) => {
      setCore = onChange;
      onChange(snapshot);
      return () => {};
    },
    ...overrides,
  });
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Native.Provider bridge={bridge}>{children}</Native.Provider>
  );
  const { result } = renderHook(useAction, { wrapper });
  return { result, setCore: (next: Core.Snapshot) => act(() => setCore(next)) };
};

const IDLE = pretendSnapshot("running", { state: { activities: [] } });

describe("Action", () => {
  describe("usePick", () => {
    it.each<[Core.ActionKey, keyof Native.Bridge, unknown[]]>([
      ["setup", "openWindow", []],
      ["fix", "openWindow", []],
      ["window", "openWindow", []],
      ["update", "openWindow", ["update"]],
      ["start", "change", [{ type: "start" }]],
      ["retry", "change", [{ type: "start" }]],
      ["stop", "change", [{ type: "stop" }]],
      ["cancel_update", "change", [{ type: "cancel_update" }]],
      ["console", "openConsole", []],
      ["copy", "copy", ["test-cell-2:9090"]],
      ["check", "check", []],
      ["hide", "hideIcon", []],
    ])("should do %s with %s", (key, method, args) => {
      const call = vi.fn();
      const ask = vi.fn();
      const { result } = renderAction(Action.usePick, pretendSnapshot(), {
        ask,
        [method]: call,
      });
      result.current(key);
      expect(call).toHaveBeenCalledExactlyOnceWith(...args);
      expect(ask).not.toHaveBeenCalled();
    });

    it("should restart a Core that records nothing with no question", () => {
      const change = vi.fn();
      const ask = vi.fn();
      const { result } = renderAction(Action.usePick, IDLE, { ask, change });
      result.current("restart");
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "restart" });
      expect(ask).not.toHaveBeenCalled();
    });

    it("should ask before a restart that interrupts a recording", async () => {
      const change = vi.fn();
      const ask = vi.fn(async () => true);
      const { result } = renderAction(Action.usePick, pretendSnapshot(), {
        ask,
        change,
      });
      result.current("restart");
      expect(change).not.toHaveBeenCalled();
      const message = "Interrupt 3 recordings to restart the Core?";
      expect(ask).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ message }),
        "Restart",
      );
      await vi.waitFor(() =>
        expect(change).toHaveBeenCalledExactlyOnceWith({ type: "restart" }),
      );
    });

    it.each<[string, Core.Snapshot]>([
      ["stopped", pretendSnapshot("held")],
      [
        "began another change",
        pretendSnapshot("running", {
          snapshot: { request: { change: { type: "stop" } } },
        }),
      ],
    ])("should not restart a Core that %s during the question", async (_, next) => {
      const change = vi.fn();
      let answer: (confirmed: boolean) => void = () => {};
      const question = new Promise<boolean>((resolve) => (answer = resolve));
      const { result, setCore } = renderAction(Action.usePick, pretendSnapshot(), {
        ask: async () => await question,
        change,
      });
      result.current("restart");
      setCore(next);
      answer(true);
      await question;
      await Promise.resolve();
      expect(change).not.toHaveBeenCalled();
    });

    it("should ask one question at a time", async () => {
      const change = vi.fn();
      const answers: ((confirmed: boolean) => void)[] = [];
      const ask = vi.fn(
        async () => await new Promise<boolean>((resolve) => answers.push(resolve)),
      );
      const { result } = renderAction(Action.usePick, pretendSnapshot(), {
        ask,
        change,
      });
      result.current("restart");
      result.current("restart");
      expect(ask).toHaveBeenCalledOnce();
      answers[0](false);
      await vi.waitFor(() => {
        result.current("restart");
        expect(ask).toHaveBeenCalledTimes(2);
      });
      expect(change).not.toHaveBeenCalled();
    });

    it("should leave the Core alone when the person says no", async () => {
      const change = vi.fn();
      const answer = Promise.resolve(false);
      const { result } = renderAction(Action.usePick, pretendSnapshot(), {
        ask: async () => await answer,
        change,
      });
      result.current("restart");
      await answer;
      await Promise.resolve();
      expect(change).not.toHaveBeenCalled();
    });
  });

  describe("useFailureAlert", () => {
    const withRequest = (error?: string): Core.Snapshot =>
      pretendSnapshot("running", {
        snapshot: { request: { change: { type: "stop" }, error } },
      });

    it("should tell about each failure once", () => {
      const tell = vi.fn();
      const { setCore } = renderAction(Action.useFailureAlert, pretendSnapshot(), {
        tell,
      });
      setCore(withRequest());
      expect(tell).not.toHaveBeenCalled();
      setCore(withRequest("the service did not stop in time"));
      setCore(withRequest("the service did not stop in time"));
      expect(tell).toHaveBeenCalledExactlyOnceWith({
        message: "Failed to stop the Core",
        detail: "The service did not stop in time.",
      });
      setCore(withRequest());
      setCore(withRequest("the service did not stop in time"));
      expect(tell).toHaveBeenCalledTimes(2);
    });

    it("should leave out the backticks of the cause", () => {
      const tell = vi.fn();
      const { setCore } = renderAction(Action.useFailureAlert, pretendSnapshot(), {
        tell,
      });
      setCore(withRequest("failed to start the `synnax` command"));
      expect(tell).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ detail: "Failed to start the synnax command." }),
      );
    });
  });
});
