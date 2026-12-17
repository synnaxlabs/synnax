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
import { Session } from "@/session";
import { createConsoleWrapper } from "@/testutil";

const quiet: Status.Log = () => {};

const Aggregator = ({ children }: PropsWithChildren): ReactElement => {
  const report = Analytics.useStatusReporter();
  return (
    <Status.Aggregator log={quiet} onAdd={report}>
      {children}
    </Status.Aggregator>
  );
};

const renderStatuses = async () => {
  const sink = createTestSink();
  const { wrapper: Base, store } = await createConsoleWrapper({
    client: null,
    preloadedState: { [Session.Analytics.SLICE_NAME]: { sessionID: "session_a" } },
  });
  const { result } = renderHook(
    () => ({ add: Status.useAdder(), handleError: Status.useErrorHandler() }),
    {
      wrapper: ({ children }) => (
        <Base>
          <PlatformAnalytics.Provider sink={sink}>
            <Aggregator>{children}</Aggregator>
          </PlatformAnalytics.Provider>
        </Base>
      ),
    },
  );
  return { sink, store, statuses: () => result.current };
};

describe("Analytics.useStatusReporter", () => {
  it("should send a shown exception to error tracking under its heading", async () => {
    const { sink, statuses } = await renderStatuses();
    const error = new Error("disk full");
    act(() => statuses().handleError(error, "Failed to save schematic"));
    expect(sink.capture.mock.calls).toEqual([["error_shown", {}]]);
    expect(sink.exception.mock.calls).toEqual([
      [{ error, heading: "Failed to save schematic" }],
    ]);
  });

  it("should mark an error with no exception without sending its text", async () => {
    const { sink, statuses } = await renderStatuses();
    act(() => statuses().add({ variant: "error", message: "Rack offline" }));
    expect(sink.capture.mock.calls).toEqual([["error_shown", {}]]);
    expect(sink.exception).not.toHaveBeenCalled();
  });

  it("should not report a status that is not an error", async () => {
    const { sink, statuses } = await renderStatuses();
    act(() => {
      statuses().add({ variant: "warning", message: "Slow" });
      statuses().add({ variant: "success", message: "Saved" });
    });
    expect(sink.capture).not.toHaveBeenCalled();
    expect(sink.exception).not.toHaveBeenCalled();
  });

  it("should report a repeated error only once per session", async () => {
    const { sink, store, statuses } = await renderStatuses();
    const fail = () =>
      statuses().handleError(new Error("disk full"), "Failed to save schematic");
    act(() => {
      for (let i = 0; i < 3; i++) fail();
    });
    expect(sink.capture).toHaveBeenCalledOnce();
    expect(sink.exception).toHaveBeenCalledOnce();
    act(() => {
      store.dispatch(Session.Analytics.setSessionID("session_b"));
    });
    act(() => fail());
    expect(sink.capture).toHaveBeenCalledTimes(2);
    expect(sink.exception).toHaveBeenCalledTimes(2);
  });

  it("should report errors that differ in their description", async () => {
    const { sink, statuses } = await renderStatuses();
    act(() => {
      statuses().handleError(new Error("disk full"), "Failed to save schematic");
      statuses().handleError(new Error("timed out"), "Failed to save schematic");
    });
    expect(sink.capture).toHaveBeenCalledTimes(2);
    expect(sink.exception).toHaveBeenCalledTimes(2);
  });
});
