// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import { act, renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Analytics } from "@/app/analytics";
import { Analytics as PlatformAnalytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";

const quiet: Status.Log = () => {};

const Aggregator = ({ children }: PropsWithChildren): ReactElement => {
  const report = Analytics.useStatusReporter();
  return (
    <Status.Aggregator log={quiet} onAdd={report}>
      {children}
    </Status.Aggregator>
  );
};

const renderStatuses = () => {
  const sink = createTestSink();
  const { result } = renderHook(
    () => ({ add: Status.useAdder(), handleError: Status.useErrorHandler() }),
    {
      wrapper: ({ children }) => (
        <PlatformAnalytics.Provider sink={sink}>
          <Aggregator>{children}</Aggregator>
        </PlatformAnalytics.Provider>
      ),
    },
  );
  return { sink, statuses: () => result.current };
};

describe("Analytics.useStatusReporter", () => {
  it("should report a shown exception to error tracking under its heading", () => {
    const { sink, statuses } = renderStatuses();
    const error = new Error("disk full");
    act(() => statuses().handleError(error, "Failed to save schematic"));
    expect(sink.capture.mock.calls).toEqual([["error_shown", {}]]);
    expect(sink.exception.mock.calls).toEqual([
      [{ error, heading: "Failed to save schematic" }],
    ]);
  });

  it("should mark an error with no exception without sending its text", () => {
    const { sink, statuses } = renderStatuses();
    act(() => statuses().add({ variant: "error", message: "Rack offline" }));
    expect(sink.capture.mock.calls).toEqual([["error_shown", {}]]);
    expect(sink.exception).not.toHaveBeenCalled();
  });

  it("should not report a status that is not an error", () => {
    const { sink, statuses } = renderStatuses();
    act(() => {
      statuses().add({ variant: "warning", message: "Slow" });
      statuses().add({ variant: "success", message: "Saved" });
    });
    expect(sink.capture).not.toHaveBeenCalled();
    expect(sink.exception).not.toHaveBeenCalled();
  });

  it("should report a repeated error only once", () => {
    const { sink, statuses } = renderStatuses();
    act(() => {
      for (let i = 0; i < 3; i++)
        statuses().handleError(new Error("disk full"), "Failed to save schematic");
    });
    expect(sink.capture).toHaveBeenCalledOnce();
    expect(sink.exception).toHaveBeenCalledOnce();
  });

  it("should report errors that differ in their description", () => {
    const { sink, statuses } = renderStatuses();
    act(() => {
      statuses().handleError(new Error("disk full"), "Failed to save schematic");
      statuses().handleError(new Error("timed out"), "Failed to save schematic");
    });
    expect(sink.capture).toHaveBeenCalledTimes(2);
    expect(sink.exception).toHaveBeenCalledTimes(2);
  });
});
