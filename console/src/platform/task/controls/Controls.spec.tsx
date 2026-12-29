// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, type status, task } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Synnax } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { createRunningRack } from "@/platform/device/testutil";
import { Task } from "@/platform/task";
import {
  clickRedeploy,
  createRegistry,
  createTaskStatus,
  isRedeployHidden,
  renderInTaskForm,
  renderInTaskFormWithClient,
  type RenderInTaskFormWithClientOptions,
} from "@/platform/task/testutil";
import { findIconButton, queryIconButton, UNREACHABLE_STATUS } from "@/testutil";

const path = deep.path<{
  config: { dataSavingDisabled: boolean; autoStart: boolean };
}>();

const client = createTestClient();
const roles = new RoleClients(client);

const CONFIG = { channels: [] };
// The server assigns config hashes; overrides.configHash is what the Driver reports
// as deployed, so leaving it unset means the running instance matches the task.
const CONFIG_HASH = "2de66015b3bdded8";

const runningValues = (overrides: { configHash?: string; rack?: number } = {}) => ({
  key: "1",
  rack: 2,
  config: CONFIG,
  configHash: CONFIG_HASH,
  status: createTaskStatus({
    details: {
      running: true,
      configHash: overrides.configHash ?? CONFIG_HASH,
      rack: overrides.rack ?? 2,
    },
  }),
});

/** Renders the controls with mock deploy and stop handlers in a task form. */
const renderControls = async (
  options: RenderInTaskFormWithClientOptions,
  props: { configuring?: boolean } = {},
) => {
  const onDeploy = vi.fn();
  const onStop = vi.fn();
  const rendered = await renderInTaskFormWithClient(
    <Task.Controls.Controls onDeploy={onDeploy} onStop={onStop} {...props} />,
    { client, ...options },
  );
  return { ...rendered, onDeploy, onStop };
};

const ACME: Task.Integration = {
  prefix: "modbus",
  name: "Acme",
  icon: <Icon.Task />,
  selectables: [],
};

describe("Controls.Controls", () => {
  // Renders a task on the rack, while another rack can run its integration.
  const renderOnRack = async (
    createTaskRack: (integration: rack.Integration) => Promise<rack.Rack>,
    taskStatus: task.Status,
  ) => {
    const prefix: rack.Integration = "mqtt";
    const beta: Task.Integration = { ...ACME, prefix, name: "Beta" };
    await createRunningRack(client, prefix);
    const taskRack = await createTaskRack(prefix);
    const rendered = await renderControls({
      values: {
        key: "1",
        type: `${beta.prefix}_read`,
        rack: taskRack.key,
        status: taskStatus,
      },
      registry: createRegistry({ integrations: [beta] }),
    });
    return { ...rendered, taskRack };
  };

  it("should warn about a stopped task rack and keep Start enabled", async () => {
    const { container, taskRack, onDeploy } = await renderOnRack(
      async (integration) =>
        await client.racks.create({
          name: uniqueName("rack"),
          integrations: [integration],
        }),
      createTaskStatus({ variant: "warning", message: "Driver not running" }),
    );
    expect(
      await screen.findByText(`Start the Driver on ${taskRack.name}.`),
    ).toBeTruthy();
    expect(screen.getByText("Driver not running")).toBeTruthy();
    fireEvent.click(await findIconButton(container, "play"));
    expect(onDeploy).toHaveBeenCalledTimes(1);
  });

  it("should name a rack without the integration over the task error", async () => {
    const { taskRack } = await renderOnRack(
      async () => await createRunningRack(client, "kafka"),
      createTaskStatus({
        variant: "error",
        message: "task type 'beta_read': task not handled by factory",
      }),
    );
    expect(
      await screen.findByText(`${taskRack.name} does not have Beta enabled`),
    ).toBeTruthy();
    expect(screen.queryByText(/not handled by factory/)).toBeNull();
  });

  it("should not call a task running while the Core is unreachable", async () => {
    const onStop = vi.fn();
    const { container } = await renderInTaskFormWithClient(
      <Synnax.TestProvider client={client} status={UNREACHABLE_STATUS}>
        <Task.Controls.Controls onDeploy={vi.fn()} onStop={onStop} />
      </Synnax.TestProvider>,
      { client, values: runningValues() },
    );
    expect(await screen.findByText("Status unknown")).toBeTruthy();
    expect(screen.queryByText("Running smoothly")).toBeNull();
    fireEvent.click(await findIconButton(container, "stop"));
    expect(onStop).toHaveBeenCalledTimes(1);
  });

  it("should show a failed deploy while the Core is unreachable", async () => {
    const failed = createTaskStatus({
      variant: "error",
      message: "Failed to deploy changes",
    });
    // The form clones its values, so the time comes from the form, as in a deploy.
    const FailedControls = () => (
      <Task.Controls.Controls
        failure={{
          error: new Error(failed.message),
          status: failed,
          taskStatusTime: Task.useStatus()?.time,
          configHash: CONFIG_HASH,
        }}
        onDeploy={vi.fn()}
        onStop={vi.fn()}
      />
    );
    await renderInTaskFormWithClient(
      <Synnax.TestProvider client={client} status={UNREACHABLE_STATUS}>
        <FailedControls />
      </Synnax.TestProvider>,
      { client, values: runningValues() },
    );
    expect(await screen.findByText("Failed to deploy changes")).toBeTruthy();
    expect(screen.queryByText("Status unknown")).toBeNull();
  });

  it("should keep Stop and the status of a running task no rack can run", async () => {
    const { container, onStop } = await renderControls({
      values: { ...runningValues(), type: "modbus_read" },
      registry: createRegistry({ integrations: [ACME] }),
    });
    await screen.findByText("Running smoothly");
    expect(screen.queryByText("No running Driver has Acme enabled")).toBeNull();
    fireEvent.click(await findIconButton(container, "stop"));
    expect(onStop).toHaveBeenCalledTimes(1);
  });

  it("should not block Start for a task type of no integration", async () => {
    const { container, onDeploy } = await renderControls({
      values: { key: "1", type: "arc" },
      registry: createRegistry({ integrations: [ACME] }),
    });
    fireEvent.click(await findIconButton(container, "play"));
    expect(onDeploy).toHaveBeenCalledTimes(1);
    expect(screen.queryByText(/No running Driver has/)).toBeNull();
  });

  it("should invoke onDeploy when the start button is pressed", async () => {
    const { container, onDeploy } = await renderControls({ values: { key: "1" } });
    fireEvent.click(await findIconButton(container, "play"));
    expect(onDeploy).toHaveBeenCalledTimes(1);
  });

  it("should invoke onStop when the task is running", async () => {
    const { container, onDeploy, onStop } = await renderControls({
      values: runningValues(),
    });
    fireEvent.click(await findIconButton(container, "stop"));
    expect(onStop).toHaveBeenCalledTimes(1);
    expect(onDeploy).not.toHaveBeenCalled();
  });

  it("should keep only stop enabled on a running task while it configures", async () => {
    const { container, onStop } = await renderControls(
      { values: runningValues({ configHash: "stale" }) },
      { configuring: true },
    );
    await screen.findByText("Configuring task");
    const redeploy = screen.getByRole("button", { name: "Redeploy" });
    expect(redeploy.getAttribute("aria-disabled")).toBe("true");
    fireEvent.click(await findIconButton(container, "stop"));
    expect(onStop).toHaveBeenCalledTimes(1);
  });

  it("should not invoke onDeploy when the task has no key", async () => {
    const { container, onDeploy } = await renderControls({
      values: { key: undefined },
    });
    fireEvent.click(await findIconButton(container, "play"));
    expect(onDeploy).not.toHaveBeenCalled();
  });

  it("should collapse the redeploy button when the running config matches", async () => {
    const { container } = await renderControls({ values: runningValues() });
    await findIconButton(container, "stop");
    expect(isRedeployHidden()).toBe(true);
  });

  it("should invoke onDeploy from the redeploy button when the task has drifted", async () => {
    const { onDeploy } = await renderControls({
      values: runningValues({ configHash: "stale" }),
    });
    await clickRedeploy();
    expect(onDeploy).toHaveBeenCalledTimes(1);
  });

  it("should disable the redeploy button while a command is in flight", async () => {
    const values = runningValues({ configHash: "stale" });
    values.status = { ...values.status, variant: "loading" };
    await renderControls({ values });
    await waitFor(() => expect(isRedeployHidden()).toBe(false));
    const button = screen.getByText("Redeploy").closest("button");
    assert(button != null);
    expect(button.getAttribute("aria-disabled")).toBe("true");
  });

  it("should collapse the redeploy button when the task is not running", async () => {
    const { container } = await renderControls({
      values: { key: "1", rack: 2, config: CONFIG },
    });
    await findIconButton(container, "play");
    expect(isRedeployHidden()).toBe(true);
  });

  it("should show no status for a task that has none", async () => {
    await renderInTaskForm(
      <Task.Controls.Controls onDeploy={vi.fn()} onStop={vi.fn()} />,
      {
        values: { key: "1", status: null },
        schema: z.object({ status: task.statusZ().optional().nullable() }),
      },
    );
    expect(await screen.findByText("No status")).toBeTruthy();
  });

  it("should expand the status on click and contract it on a second click", async () => {
    await renderControls({
      values: { status: createTaskStatus({ message: "Running smoothly" }) },
    });
    expect(screen.queryByText("Copy diagnostics")).toBeNull();
    fireEvent.click(await screen.findByText("Running smoothly"));
    expect(await screen.findByText("Copy diagnostics")).toBeTruthy();
    fireEvent.click(screen.getByText("Running smoothly"));
    await waitFor(() => expect(screen.queryByText("Copy diagnostics")).toBeNull());
  });

  describe("start name", () => {
    /** @returns a stopped task whose status reports hash deployed. */
    const stoppedValues = (deployed?: string, variant: status.Variant = "success") => ({
      key: "1",
      rack: 2,
      config: CONFIG,
      configHash: CONFIG_HASH,
      ...(deployed != null && {
        status: createTaskStatus({
          variant,
          details: { running: false, configHash: deployed, rack: 2 },
        }),
      }),
    });

    it.each<[string, string, string | undefined, status.Variant?]>([
      ["Deploy and start", "a task that never ran", undefined],
      ["Deploy and start", "a config that changed since the task last ran", "stale"],
      ["Deploy and start", "a start that built no instance", "", "error"],
      ["Start", "the config that the task last ran", CONFIG_HASH],
      ["Start", "the config whose run ended in an error", CONFIG_HASH, "error"],
    ])("should name the start button %s for %s", async (name, _, deployed, variant) => {
      const { container } = await renderControls({
        values: stoppedValues(deployed, variant),
      });
      const start = await findIconButton(container, "play");
      await waitFor(() => expect(start.getAttribute("aria-label")).toBe(name));
    });

    it("should name the start button Deploy and start for a user who cannot edit", async () => {
      const { container } = await renderControls({
        values: stoppedValues("stale"),
        mode: "preview",
      });
      const start = await findIconButton(container, "play");
      await waitFor(() =>
        expect(start.getAttribute("aria-label")).toBe("Deploy and start"),
      );
    });
  });

  describe("settings", () => {
    const SETTINGS = { channels: [], dataSavingDisabled: false, autoStart: false };

    const getSetting = (name: string): HTMLButtonElement =>
      screen.getByRole("button", { name });

    it("should turn data saving off from the footer", async () => {
      const { form } = await renderControls({ values: { config: SETTINGS } });
      const button = await waitFor(() => getSetting("Data saving"));
      expect(button.textContent).toBe("On");
      fireEvent.click(button);
      expect(form.current?.get(path.config.dataSavingDisabled).value).toBe(true);
      expect(getSetting("Data saving").textContent).toBe("Off");
    });

    it("should turn auto start on from the footer", async () => {
      const { form } = await renderControls({ values: { config: SETTINGS } });
      const button = await waitFor(() => getSetting("Auto start"));
      expect(button.textContent).toBe("Off");
      fireEvent.click(button);
      expect(form.current?.get(path.config.autoStart).value).toBe(true);
      expect(getSetting("Auto start").textContent).toBe("On");
    });

    it("should show the settings in preview mode without letting them change", async () => {
      const { form } = await renderControls({
        values: { config: SETTINGS },
        mode: "preview",
      });
      const button = await waitFor(() => getSetting("Data saving"));
      expect(button.getAttribute("aria-disabled")).toBe("true");
      fireEvent.click(button);
      expect(form.current?.get(path.config.dataSavingDisabled).value).toBe(false);
    });

    it("should leave out a setting the config does not carry", async () => {
      await renderControls({ values: { config: { channels: [], autoStart: false } } });
      await waitFor(() => getSetting("Auto start"));
      expect(screen.queryByRole("button", { name: "Data saving" })).toBeNull();
    });
  });

  describe("permission to command the task", () => {
    it("should show a viewer the status without any action", async () => {
      const viewer = await roles.get("Viewer");
      const { container } = await renderControls({
        client: viewer,
        values: runningValues({ configHash: "stale" }),
      });
      await waitFor(() => expect(screen.getByText("Running smoothly")).toBeTruthy());
      expect(queryIconButton(container, "stop")).toBeNull();
      expect(queryIconButton(container, "play")).toBeNull();
      expect(screen.queryByText("Redeploy")).toBeNull();
    });

    it("should offer an operator the full action row", async () => {
      const operator = await roles.get("Operator");
      const { container } = await renderControls({
        client: operator,
        values: runningValues({ configHash: "stale" }),
      });
      await findIconButton(container, "stop");
      await waitFor(() => expect(isRedeployHidden()).toBe(false));
    });
  });
});
