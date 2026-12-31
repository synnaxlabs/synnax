// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { TimeStamp } from "@synnaxlabs/x";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Task } from "@/platform/task";
import {
  createRegistry,
  createTaskStatus,
  expectButtonTooltip,
  expectRedeployTooltip,
  renderInTaskFormWithClient,
} from "@/platform/task/testutil";
import { renderWithConsole } from "@/testutil";

const client = createTestClient();

describe("Controls.Controls status", () => {
  it("should draw the time with tabular digits and the description in Inter", async () => {
    const time = TimeStamp.now();
    await renderInTaskFormWithClient(
      <Task.Controls.Controls onDeploy={vi.fn()} onStop={vi.fn()} />,
      {
        client,
        values: {
          status: createTaskStatus({
            message: "Running smoothly",
            description: "Read 8 channels",
            time,
          }),
        },
      },
    );
    fireEvent.click(await screen.findByText("Running smoothly"));
    await screen.findByText("Copy diagnostics");
    expect(treatment(screen.getByText(time.toString("time", "local")))).toBe("numeric");
    expect(treatment(screen.getByText("Read 8 channels"))).toBe("prose");
  });
});

describe("Controls.Controls redeploy", () => {
  // A running task whose config changed since its deploy offers Redeploy.
  const DRIFTED = {
    configHash: "current",
    status: createTaskStatus({ details: { running: true, configHash: "deployed" } }),
  };

  it("should show the redeploy tooltip that it receives", async () => {
    await renderInTaskFormWithClient(
      <Task.Controls.Controls
        redeployTooltip="The ICD changed. Redeploy to apply."
        onDeploy={vi.fn()}
        onStop={vi.fn()}
      />,
      { client, values: DRIFTED },
    );
    await expectRedeployTooltip("The ICD changed. Redeploy to apply.");
  });

  it("should say that the config changed when it receives no tooltip", async () => {
    await renderInTaskFormWithClient(
      <Task.Controls.Controls onDeploy={vi.fn()} onStop={vi.fn()} />,
      { client, values: DRIFTED },
    );
    await expectRedeployTooltip(
      "Configuration changed since deploy. Redeploy to apply.",
    );
  });

  it("should say that a running task configures while it redeploys", async () => {
    await renderInTaskFormWithClient(
      <Task.Controls.Controls configuring onDeploy={vi.fn()} onStop={vi.fn()} />,
      { client, values: DRIFTED },
    );
    await expectRedeployTooltip("Configuring task");
  });
});

describe("Controls disabled reason", () => {
  it("should name the action in the tooltip of an enabled Start", async () => {
    await renderWithConsole(
      <Task.Controls.Bar status={createTaskStatus()} running={false} />,
    );
    await expectButtonTooltip("Start", "Start");
  });

  it("should show the reason in the tooltip of a disabled Start", async () => {
    const reason =
      "No running Driver has Acme enabled. Start a Driver with Acme enabled.";
    await renderWithConsole(
      <Task.Controls.Bar
        status={createTaskStatus()}
        running={false}
        disabledReason={reason}
      />,
    );
    await expectButtonTooltip("Start", reason);
  });

  it("should show the reason in the tooltip of a drifted, disabled Redeploy", async () => {
    const reason = "No Driver selected. Select a Driver to run the automation.";
    await renderWithConsole(
      <Task.Controls.Bar
        status={createTaskStatus()}
        running
        drifted
        redeployTooltip="Configuration changed since deploy. Redeploy to apply."
        disabledReason={reason}
      />,
    );
    await expectRedeployTooltip(reason);
  });

  it("should show the loading status in the tooltip of Redeploy", async () => {
    await renderWithConsole(
      <Task.Controls.Bar
        status={createTaskStatus({ variant: "loading", message: "Starting task" })}
        running
        drifted
        startStopVariant="loading"
      />,
    );
    await expectRedeployTooltip("Starting task");
  });

  it("should say that the task loads when no loading status shows", async () => {
    await renderWithConsole(
      <Task.Controls.Bar
        status={createTaskStatus()}
        running
        drifted
        startStopVariant="loading"
      />,
    );
    await expectRedeployTooltip("Task is loading");
  });

  it("should join the message and description of a block on every rack", async () => {
    // A fake integration, so that no rack on the shared Core can run it.
    const acme: Task.Integration = {
      prefix: "acme" as rack.Integration,
      name: "Acme",
      icon: <Icon.Task />,
      selectables: [],
    };
    await renderInTaskFormWithClient(
      <Task.Controls.Controls onDeploy={vi.fn()} onStop={vi.fn()} />,
      {
        client,
        values: { key: "1", type: "acme_read" },
        registry: createRegistry({ integrations: [acme] }),
      },
    );
    await expectButtonTooltip(
      "Start",
      "No running Driver has Acme enabled. Start a Driver with Acme enabled.",
    );
  });

  it("should say that a stopped task configures while it deploys", async () => {
    await renderInTaskFormWithClient(
      <Task.Controls.Controls configuring onDeploy={vi.fn()} onStop={vi.fn()} />,
      { client, values: { key: "1", configHash: "edited" } },
    );
    await expectButtonTooltip("Deploy and start", "Configuring task");
  });
});
