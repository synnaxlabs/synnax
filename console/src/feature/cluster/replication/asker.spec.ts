// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { createAsker } from "@/feature/cluster/replication/asker";

interface Call {
  question: string;
  resolve: (answer: string) => void;
  reject: (error: Error) => void;
}

const createCore = () => {
  const calls: Call[] = [];
  const onAnswer = vi.fn<(answer: string) => void>();
  const onError = vi.fn<(error: Error) => void>();
  const asker = createAsker<string, string>({
    ask: async (question) =>
      await new Promise((resolve, reject) => calls.push({ question, resolve, reject })),
    onAnswer,
    onError,
  });
  return { asker, calls, onAnswer, onError };
};

describe("createAsker", () => {
  it("should ask only the newest of the questions that came during a call", async () => {
    const { asker, calls, onAnswer } = createCore();
    asker.ask("first");
    asker.ask("second");
    asker.ask("third");
    expect(calls.map(({ question }) => question)).toEqual(["first"]);
    calls[0].resolve("old");
    await expect.poll(() => calls.length).toBe(2);
    expect(calls[1].question).toBe("third");
    expect(onAnswer).not.toHaveBeenCalled();
    calls[1].resolve("new");
    await expect.poll(() => onAnswer.mock.calls).toEqual([["new"]]);
  });

  it("should ask again after a call that failed", async () => {
    const { asker, calls, onAnswer, onError } = createCore();
    asker.ask("first");
    calls[0].reject(new Error("no such folder"));
    await expect.poll(() => onError.mock.calls.length).toBe(1);
    expect(onError.mock.calls[0][0].message).toBe("no such folder");
    asker.ask("second");
    expect(calls).toHaveLength(2);
    calls[1].resolve("answer");
    await expect.poll(() => onAnswer.mock.calls).toEqual([["answer"]]);
  });

  it("should not tell of a failed call when a newer question waits", async () => {
    const { asker, calls, onError } = createCore();
    asker.ask("first");
    asker.ask("second");
    calls[0].reject(new Error("old"));
    await expect.poll(() => calls.length).toBe(2);
    expect(onError).not.toHaveBeenCalled();
  });

  it("should say nothing and ask nothing once it is stopped", async () => {
    const { asker, calls, onAnswer } = createCore();
    asker.ask("first");
    asker.ask("second");
    asker.stop();
    calls[0].resolve("late");
    await new Promise((resolve) => setTimeout(resolve));
    asker.ask("third");
    expect(calls).toHaveLength(1);
    expect(onAnswer).not.toHaveBeenCalled();
  });
});
