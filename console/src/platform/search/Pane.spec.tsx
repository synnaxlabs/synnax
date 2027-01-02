// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CSS } from "@/platform/css";
import { createTestRange } from "@/platform/range/testutil";
import { Search } from "@/platform/search";
import { createConsoleWrapper, renderWithStatus, UNREACHABLE_STATUS } from "@/testutil";

const stateOf = (crude: status.Crude, running: boolean): string | null =>
  render(<Search.TaskState status={status.create(crude)} running={running} />).container
    .textContent;

const FAILED = { message: "Node failed", description: "The divide node failed" };

describe("Search.TaskState", () => {
  it("should show a problem and its cause, whether or not the task runs", () => {
    expect(stateOf({ ...FAILED, variant: "warning" }, true)).toEqual(
      "Node failedThe divide node failed",
    );
    expect(stateOf({ ...FAILED, variant: "error" }, false)).toEqual(
      "Node failedThe divide node failed",
    );
  });

  it("should not call a task running while the Core is unreachable", async () => {
    await renderWithStatus(
      <Search.TaskState
        status={status.create({ variant: "success", message: "Running" })}
        running
      />,
      { client: null, status: UNREACHABLE_STATUS },
    );
    expect(screen.getByText("Status unknown")).toBeTruthy();
    expect(screen.queryByText("Running")).toBeNull();
  });

  it("should show code in the cause as code", () => {
    const { container } = render(
      <Search.TaskState
        status={status.create({
          variant: "error",
          message: "Node failed",
          description: "Check `sensor_1`.",
        })}
        running
      />,
    );
    expect(container.querySelector("code")?.textContent).toBe("sensor_1");
  });

  it("should show the message of a task that is changing state, while it runs", () => {
    expect(stateOf({ variant: "loading", message: "Stopping task" }, true)).toEqual(
      "Stopping task",
    );
  });

  it("should show a running task as running", () => {
    expect(stateOf({ variant: "success", message: "Task started" }, true)).toEqual(
      "Running",
    );
  });

  it("should show a task that is not running as stopped, with no cause", () => {
    expect(
      stateOf(
        { variant: "success", message: "Task stopped", description: "Stopped by Arc" },
        false,
      ),
    ).toEqual("Stopped");
  });

  it("should show a disabled state as it is", () => {
    expect(
      stateOf({ variant: "disabled", message: "Task not deployed" }, false),
    ).toEqual("Task not deployed");
  });
});

describe("Search.RangeList", () => {
  it("should show each range in its own color", async () => {
    const client = createTestClient();
    const red = await createTestRange(client, {
      color: { type: "fixed", value: "#dc136c" },
    });
    const plain = await createTestRange(client);
    const blue = await createTestRange(client, {
      color: { type: "fixed", value: "#0f62fe" },
    });
    const { wrapper } = await createConsoleWrapper({ client });
    render(
      <Search.RangeList
        refs={[blue, plain, red].map(({ key }) => ({ variant: "key", key }))}
      />,
      { wrapper },
    );
    const colorOf = (name: string): string | undefined =>
      screen
        .getByText(name)
        .closest(`.${CSS.BE("palette", "entry")}`)
        ?.querySelector("svg")
        ?.style.getPropertyValue("--pluto-symbol-color");
    await waitFor(() => {
      expect(colorOf(red.name)).toBe("220, 19, 108");
      expect(colorOf(plain.name)).toBe("");
      expect(colorOf(blue.name)).toBe("15, 98, 254");
    });
  });
});
