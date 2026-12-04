// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Search } from "@/platform/search";

const stateOf = (variant: status.Variant, running: boolean): string | null =>
  render(
    <Search.TaskState
      status={status.create({
        variant,
        message: "Node failed",
        description: "The divide node failed",
      })}
      running={running}
    />,
  ).container.textContent;

describe("Search.TaskState", () => {
  it("should show a problem and its cause, whether or not the task runs", () => {
    expect(stateOf("warning", true)).toEqual("Node failedThe divide node failed");
    expect(stateOf("error", false)).toEqual("Node failedThe divide node failed");
  });

  it("should show a running task as running", () => {
    expect(stateOf("success", true)).toMatch(/^Running/);
  });

  it("should show a task that is not running as stopped", () => {
    expect(stateOf("success", false)).toEqual("Stopped");
  });

  it("should show a disabled state as it is", () => {
    expect(stateOf("disabled", false)).toEqual("Node failedThe divide node failed");
  });
});
