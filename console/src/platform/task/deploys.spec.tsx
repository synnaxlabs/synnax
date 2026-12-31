// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { describe, expect, it, vi } from "vitest";

import { Task } from "@/platform/task";
import { createRegistry } from "@/platform/task/testutil";

const REGISTRY = createRegistry();

const wrapper = ({ children }: PropsWithChildren) => (
  <Task.RegistryProvider registry={REGISTRY}>{children}</Task.RegistryProvider>
);

const renderDeploys = () => renderHook(() => Task.useDeploys(), { wrapper }).result;

const createFailure = (error: unknown = new Error("failed")) => ({
  error,
  status: status.fromException(error, "Failed to start task"),
  configHash: "",
});

describe("useDeploys", () => {
  it("should run one deploy of a task at a time", async () => {
    const result = renderDeploys();
    const key = uuid.create();
    const gate = Promise.withResolvers<void>();
    const deploy = vi.fn(async () => await gate.promise);
    const onError = vi.fn(createFailure);
    act(() => void result.current.run(key, { deploy, onError }));
    expect(result.current.isActive(key)).toBe(true);
    await act(async () => await result.current.run(key, { deploy, onError }));
    expect(deploy).toHaveBeenCalledTimes(1);
    await act(async () => gate.resolve());
    expect(result.current.isActive(key)).toBe(false);
  });

  it("should abort the signal of the deploy it cancels, and no other", async () => {
    const result = renderDeploys();
    const signals: AbortSignal[] = [];
    const deploy = async (signal: AbortSignal) => {
      signals.push(signal);
      await new Promise(() => {});
    };
    const [cancelled, kept] = [uuid.create(), uuid.create()];
    act(() => void result.current.run(cancelled, { deploy, onError: createFailure }));
    act(() => void result.current.run(kept, { deploy, onError: createFailure }));
    act(() => result.current.cancel(cancelled));
    expect(signals.map(({ aborted }) => aborted)).toEqual([true, false]);
  });

  it("should keep the failure of a deploy until the next one starts", async () => {
    const result = renderDeploys();
    const key = uuid.create();
    const error = new Error("The device has no port 7");
    const onError = vi.fn(createFailure);
    const deploy = async () => await Promise.reject(error);
    await act(async () => await result.current.run(key, { deploy, onError }));
    expect(onError).toHaveBeenCalledWith(error);
    expect(result.current.isActive(key)).toBe(false);
    expect(result.current.failureOf(key)?.error).toBe(error);
    expect(result.current.failureOf(uuid.create())).toBeUndefined();
    await act(
      async () => await result.current.run(key, { deploy: async () => {}, onError }),
    );
    expect(result.current.failureOf(key)).toBeUndefined();
  });
});
