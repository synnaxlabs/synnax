// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, type task } from "@synnaxlabs/client";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Search } from "@/platform/search";
import { renderWithStatus, UNREACHABLE_STATUS } from "@/testutil";

const taskStatus = (
  variant: status.Variant,
  running: boolean,
): NonNullable<task.Payload["status"]> =>
  status.create<ReturnType<typeof task.statusDetailsZ>>({
    variant,
    message: "Starting task",
    details: { running, cmd: "", configHash: "", rack: 0 },
  });

const summaryOf = (s: task.Payload["status"]): string | null =>
  render(<Search.TaskSummary status={s} />).container.textContent;

describe("Search.TaskSummary", () => {
  it("should show a running task as running", () => {
    expect(summaryOf(taskStatus("success", true))).toEqual("Running");
  });

  it("should name an error or a warning, whether or not the task runs", () => {
    expect(summaryOf(taskStatus("error", true))).toEqual("Error");
    expect(summaryOf(taskStatus("warning", false))).toEqual("Warning");
  });

  it("should show the message of a task that is changing state", () => {
    expect(summaryOf(taskStatus("loading", false))).toEqual("Starting task");
  });

  it("should not call a task running while the Core is unreachable", async () => {
    await renderWithStatus(
      <Search.TaskSummary status={taskStatus("success", true)} />,
      {
        client: null,
        status: UNREACHABLE_STATUS,
      },
    );
    expect(screen.getByText("Status unknown")).toBeTruthy();
    expect(screen.queryByText("Running")).toBeNull();
  });

  it("should show nothing for a stopped task while the Core is unreachable", async () => {
    await renderWithStatus(
      <Search.TaskSummary status={taskStatus("success", false)} />,
      { client: null, status: UNREACHABLE_STATUS },
    );
    expect(screen.queryByText("Status unknown")).toBeNull();
  });

  it("should show nothing for a stopped task, or one with no status", () => {
    expect(summaryOf(taskStatus("success", false))).toEqual("");
    expect(summaryOf(taskStatus("disabled", false))).toEqual("");
    expect(summaryOf(undefined)).toEqual("");
  });
});
