// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status as clientStatus } from "@synnaxlabs/client";
import { Status as Base } from "@synnaxlabs/lyra/status";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { Status } from "@/status";
import { status } from "@/status/aether";

/** Reports statuses through the aggregator's adder, as a worker component does. */
class Reporter extends aether.Leaf<typeof Reporter.stateZ> {
  static readonly TYPE = "status-test-reporter";
  static readonly stateZ = z.object({});
  override schema = Reporter.stateZ;
  add: status.Adder = () => {};

  override afterUpdate(ctx: aether.Context): void {
    this.add = status.useAdder(ctx);
  }
}

const ReporterMount = () => {
  Aether.use({ type: Reporter.TYPE, schema: Reporter.stateZ, initialState: {} });
  return null;
};

const REGISTRY = { ...status.REGISTRY, [Reporter.TYPE]: Reporter };

const mount = async (onAdd?: (stat: Base.Status) => void) => {
  const [workerSide, mainSide] = aether.createMockPair();
  const root = aether.render({ worker: workerSide, registry: REGISTRY });
  const wrapper = ({ children }: PropsWithChildren) => (
    <Aether.Provider worker={mainSide} strictWriters>
      <Status.Aggregator onAdd={onAdd}>
        <ReporterMount />
        {children}
      </Status.Aggregator>
    </Aether.Provider>
  );
  const { result } = renderHook(() => Base.useNotifications(), { wrapper });
  await waitFor(() => expect(root.children).toHaveLength(1));
  const worker = root.children[0] as status.Aggregator;
  await waitFor(() => expect(worker.children).toHaveLength(1));
  const reporter = worker.children[0] as Reporter;
  const report = (spec: clientStatus.Crude) =>
    act(() => worker.setState({ statuses: [clientStatus.create(spec)] }));
  const messages = () => result.current.statuses.map((s) => s.message);
  return { worker, reporter, report, messages };
};

describe("Status.Aggregator", () => {
  it("should replace a status with a worker status that has the same key", async () => {
    const { report, messages } = await mount();
    report({ key: "gl", variant: "error", message: "WebGL context lost" });
    await waitFor(() => expect(messages()).toEqual(["WebGL context lost"]));
    report({ key: "gl", variant: "success", message: "WebGL context restored" });
    await waitFor(() => expect(messages()).toEqual(["WebGL context restored"]));
  });

  it("should forward each status of a burst longer than the worker keeps", async () => {
    const onAdd = vi.fn<(stat: Base.Status) => void>();
    const { worker, reporter } = await mount(onAdd);
    const count = 2 * status.HISTORY;
    act(() => {
      for (let i = 0; i < count; i++)
        reporter.add({ key: `s${i}`, variant: "info", message: `status ${i}` });
    });
    await waitFor(() => expect(onAdd).toHaveBeenCalledTimes(count));
    const keys = onAdd.mock.calls.map(([stat]) => stat.key);
    expect(new Set(keys).size).toBe(count);
    expect(worker.state.statuses).toHaveLength(status.HISTORY);
    expect(worker.state.statuses.at(-1)?.key).toBe(`s${count - 1}`);
  });
});
