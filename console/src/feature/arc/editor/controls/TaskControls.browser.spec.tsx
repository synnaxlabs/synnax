// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, type connection, type Synnax as Client, task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { Arc, Synnax } from "@synnaxlabs/pluto";
import { crdt } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { Suspense } from "react";
import { describe, expect, it } from "vitest";

import { TaskControls } from "@/feature/arc/editor/controls";
import { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { createArcBeforeUnits } from "@/platform/arc/testutil";
import {
  awaitCommand,
  clickRedeploy,
  expectRedeployTooltip,
  getControlsFrame,
  reportTaskRunning,
} from "@/platform/task/testutil";
import {
  collapseSelectTrigger,
  createConsoleWrapper,
  findDialogTrigger,
  findDialogTriggerByText,
  findIconButton,
  getIconButton,
  pickOption,
  queryIcon,
  queryIconButton,
  renderSuspended,
  UNREACHABLE_STATUS,
} from "@/testutil";

const client = createTestClient();

const createArcRack = async () =>
  await client.racks.create({ name: uniqueName("rack"), integrations: ["arc"] });

const createAutomation = async () =>
  await client.arcs.create({
    name: uniqueName("arc"),
    type: "automation",
    source: { mode: "text" },
  });

const renderControls = async (
  arcKey: arc.Key,
  as: Client = client,
  analytics: Analytics.Sink = Analytics.NOOP,
  status?: connection.Status,
) => {
  const { wrapper } = await createConsoleWrapper({ client: as });
  return await renderSuspended(
    <Analytics.Provider sink={analytics}>
      <Suspense fallback={null}>
        <Arc.Suspended arcKey={arcKey}>
          <Synnax.TestProvider client={as} status={status}>
            <TaskControls.TaskControls />
          </Synnax.TestProvider>
        </Arc.Suspended>
      </Suspense>
    </Analytics.Provider>,
    { wrapper },
  );
};

describe("TaskControls", () => {
  it("should bind the rack when one is picked", async () => {
    const rck = await createArcRack();
    const a = await createAutomation();
    const { container } = await renderControls(a.key);
    await waitFor(() =>
      expect(getIconButton(container, "play").getAttribute("aria-disabled")).toBe(
        "true",
      ),
    );
    fireEvent.click(await findDialogTrigger());
    await pickOption(rck.name, "Search Drivers...");
    await waitFor(async () => {
      const tsk = await client.arcs.task.retrieve(a.key);
      expect(tsk).not.toBeNull();
      expect(tsk?.rack).toBe(rck.key);
      expect(tsk?.config.arcKey).toBe(a.key);
    });
    await waitFor(() =>
      expect(getIconButton(container, "play").getAttribute("aria-disabled")).toBeNull(),
    );
  });

  it("should keep the start button in view at every width", async () => {
    const a = await createAutomation();
    await client.arcs.updateTask(a.key, { rack: (await createArcRack()).key });
    const { container } = await renderControls(a.key);
    const play = await findIconButton(container, "play");
    const bar = getControlsFrame(container);
    const pane = bar.parentElement;
    if (pane == null) throw new Error("the controls have no pane");
    pane.classList.add("console-arc");
    // 601 is the least width with the actions beside the status.
    [320, 600, 601, 621, 900].forEach((width) => {
      pane.style.width = `${width}px`;
      expect(pane.getBoundingClientRect().width).toBe(width);
      const { right } = play.getBoundingClientRect();
      expect(right, `at ${width} px`).toBeLessThan(bar.getBoundingClientRect().right);
    });
  });

  it("should start the arc from the play button", async () => {
    const rck = await createArcRack();
    const a = await createAutomation();
    const tsk = await client.arcs.updateTask(a.key, { rack: rck.key });
    if (tsk == null) throw new Error("expected a deployment task");
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      const { container } = await renderControls(a.key);
      await waitFor(() =>
        expect(
          getIconButton(container, "play").getAttribute("aria-disabled"),
        ).toBeNull(),
      );
      fireEvent.click(getIconButton(container, "play"));
      const cmd = await awaitCommand(streamer, tsk.key);
      expect(cmd.type).toBe("start");
    } finally {
      streamer.close();
    }
  });

  it("should not call the arc running while the Core is unreachable", async () => {
    const rck = await createArcRack();
    const a = await createAutomation();
    const tsk = await client.arcs.updateTask(a.key, { rack: rck.key });
    if (tsk == null) throw new Error("expected a deployment task");
    await reportTaskRunning(client, tsk);
    await renderControls(a.key, client, Analytics.NOOP, UNREACHABLE_STATUS);
    await screen.findByText("Status unknown");
    await screen.findByText(/The Console cannot reach the Core/);
  });

  it("should report the automation it deployed", async () => {
    const rck = await createArcRack();
    const a = await createAutomation();
    await client.arcs.updateTask(a.key, { rack: rck.key });
    const analytics = createTestSink();
    const { container } = await renderControls(a.key, client, analytics);
    await waitFor(() =>
      expect(getIconButton(container, "play").getAttribute("aria-disabled")).toBeNull(),
    );
    fireEvent.click(getIconButton(container, "play"));
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("automation_deployed", {}),
    );
  });

  it("should offer a start that picks up the synced config when the arc drifts", async () => {
    const rck = await createArcRack();
    const a = await createAutomation();
    const tsk = await client.arcs.updateTask(a.key, { rack: rck.key });
    if (tsk == null) throw new Error("expected a deployment task");
    await reportTaskRunning(client, tsk);
    const gen = new crdt.Text(2);
    await client.arcs.dispatch(
      a.key,
      gen.insert(0, "a -> b").map((op) => arc.insertChar(op)),
    );
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      await renderControls(a.key);
      await clickRedeploy();
      const cmd = await awaitCommand(streamer, tsk.key);
      expect(cmd.type).toBe("start");
    } finally {
      streamer.close();
    }
    await waitFor(async () => {
      const restamped = await client.tasks.retrieve(tsk.key);
      expect(restamped.config.hash).not.toEqual(tsk.config.hash);
    });
  });

  it("should say the automation was edited in the redeploy tooltip", async () => {
    const rck = await createArcRack();
    const a = await createAutomation();
    const tsk = await client.arcs.updateTask(a.key, { rack: rck.key });
    if (tsk == null) throw new Error("expected a deployment task");
    await reportTaskRunning(client, tsk);
    const gen = new crdt.Text(2);
    await client.arcs.dispatch(
      a.key,
      gen.insert(0, "a -> b").map((op) => arc.insertChar(op)),
    );
    await renderControls(a.key);
    await expectRedeployTooltip("Automation edited. Redeploy to apply.");
  });

  it("should say that the channels got units in the redeploy tooltip", async () => {
    const { arc: a, task: tsk } = await createArcBeforeUnits();
    await reportTaskRunning(client, tsk);
    await renderControls(a.key);
    await expectRedeployTooltip("Channel units added. Redeploy to apply.");
  });

  it("should name the module that changed in the redeploy tooltip", async () => {
    const rck = await createArcRack();
    const [trig, out] = await client.channels.create([
      { name: uniqueName("trig"), dataType: "uint8", virtual: true },
      { name: uniqueName("out"), dataType: "int64", virtual: true },
    ]);
    const moduleName = uniqueName("mod");
    const flow = `${trig.name} -> ${moduleName}.f() -> ${out.name}`;
    const m = await client.arcs.create({
      name: moduleName,
      type: "module",
      source: {
        mode: "text",
        text: { raw: "export func f() {t u8} i64 { return 1 }" },
      },
    });
    const a = await client.arcs.create({
      name: uniqueName("arc"),
      type: "automation",
      source: {
        mode: "text",
        text: {
          raw: `import ${moduleName}\n\n${flow}`,
        },
      },
    });
    const tsk = await client.arcs.updateTask(a.key, { rack: rck.key });
    if (tsk == null) throw new Error("expected a deployment task");
    await reportTaskRunning(client, tsk);
    const gen = new crdt.Text(2);
    await client.arcs.dispatch(
      m.key,
      gen
        .insert(0, "\nexport func g() i64 { return 2 }\n")
        .map((op) => arc.insertChar(op)),
    );
    await expect
      .poll(async () => await client.arcs.retrieveChanges(a.key), { timeout: 5000 })
      .toEqual([{ type: "module", path: moduleName, kind: "changed" }]);
    await renderControls(a.key);
    await expectRedeployTooltip(`Module ${moduleName} changed. Redeploy to apply.`);
  });

  it("should show a module's compile status and no actions", async () => {
    const a = await client.arcs.create({
      name: uniqueName("mod"),
      type: "module",
      source: { mode: "text", text: { raw: "export func f() i64 { return 1 }" } },
    });
    const { container } = await renderControls(a.key);
    await screen.findByText("Compiled");
    expect(queryIconButton(container, "play")).toBeNull();
    expect(queryIcon(container, "refresh")).toBeNull();
  });

  it("should show why a module failed to compile", async () => {
    const a = await client.arcs.create({
      name: uniqueName("mod"),
      type: "module",
      source: { mode: "text", text: { raw: "export func f() i64 { return x }" } },
    });
    await renderControls(a.key);
    await screen.findByText("Failed to compile");
  });

  describe("performance", () => {
    it("should disable the select while no rack is bound", async () => {
      const a = await createAutomation();
      await renderControls(a.key);
      const trigger = await findDialogTriggerByText("Auto");
      expect(trigger.getAttribute("aria-disabled")).toBe("true");
    });

    it("should show the stored level with its glyph as the trigger icon", async () => {
      const rck = await createArcRack();
      const a = await createAutomation();
      await client.arcs.updateTask(a.key, { rack: rck.key, performance: "medium" });
      await renderControls(a.key);
      const trigger = await findDialogTriggerByText("Medium");
      expect(queryIcon(trigger, "meter-medium")).toBe(trigger.firstElementChild);
    });

    it("should list every level with no search", async () => {
      const rck = await createArcRack();
      const a = await createAutomation();
      await client.arcs.updateTask(a.key, { rack: rck.key });
      await renderControls(a.key);
      const trigger = await findDialogTriggerByText("Auto");
      await waitFor(() => expect(trigger.getAttribute("aria-disabled")).toBeNull());
      fireEvent.click(trigger);
      await waitFor(() =>
        expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
          expect.stringMatching(/^Auto/),
          expect.stringMatching(/^Low/),
          expect.stringMatching(/^Medium/),
          expect.stringMatching(/^High/),
        ]),
      );
      expect(screen.queryByPlaceholderText(/Search/)).toBeNull();
    });

    it("should name the level in the tooltip of a collapsed trigger", async () => {
      const rck = await createArcRack();
      const a = await createAutomation();
      await client.arcs.updateTask(a.key, { rack: rck.key, performance: "medium" });
      await renderControls(a.key);
      const trigger = await findDialogTriggerByText("Medium");
      await waitFor(() => expect(trigger.getAttribute("aria-disabled")).toBeNull());
      collapseSelectTrigger(trigger);
      fireEvent.pointerOver(trigger, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe("Medium");
    });

    it("should set the level of a bound arc", async () => {
      const rck = await createArcRack();
      const a = await createAutomation();
      await client.arcs.updateTask(a.key, { rack: rck.key });
      await renderControls(a.key);
      const trigger = await findDialogTriggerByText("Auto");
      await waitFor(() => expect(trigger.getAttribute("aria-disabled")).toBeNull());
      fireEvent.click(trigger);
      fireEvent.click(await screen.findByText("High"));
      await waitFor(async () => {
        const tsk = await client.arcs.task.retrieve(a.key);
        expect(tsk?.config.performance).toBe("high");
        expect(tsk?.rack).toBe(rck.key);
      });
    });
  });

  describe("without permission to command the task", () => {
    it("should show the settings read-only and no start", async () => {
      const rck = await createArcRack();
      const a = await createAutomation();
      await client.arcs.updateTask(a.key, { rack: rck.key, autoStart: true });
      const viewer = await createTestClientWithRole(client, "Viewer");
      const { container } = await renderControls(a.key, viewer);
      const toggle = await screen.findByRole("button", { name: "Auto start" });
      await waitFor(() => expect(toggle.textContent).toBe("On"));
      expect(toggle.getAttribute("aria-disabled")).toBe("true");
      const rackTrigger = container.querySelector(".console-rack-select__trigger");
      expect(rackTrigger?.getAttribute("aria-disabled")).toBe("true");
      expect(queryIconButton(container, "play")).toBeNull();
      expect(queryIconButton(container, "stop")).toBeNull();
    });
  });

  describe("auto start", () => {
    const findToggle = async (): Promise<HTMLElement> =>
      await screen.findByRole("button", { name: "Auto start" });

    it("should disable the toggle while no rack is bound", async () => {
      const a = await createAutomation();
      await renderControls(a.key);
      expect((await findToggle()).getAttribute("aria-disabled")).toBe("true");
    });

    it("should show the stored value", async () => {
      const rck = await createArcRack();
      const a = await createAutomation();
      await client.arcs.updateTask(a.key, { rack: rck.key, autoStart: true });
      await renderControls(a.key);
      await waitFor(async () => expect((await findToggle()).textContent).toBe("On"));
    });

    it("should turn on auto start of a bound arc", async () => {
      const rck = await createArcRack();
      const a = await createAutomation();
      await client.arcs.updateTask(a.key, { rack: rck.key });
      await renderControls(a.key);
      const toggle = await findToggle();
      await waitFor(() => expect(toggle.getAttribute("aria-disabled")).toBeNull());
      expect(toggle.textContent).toBe("Off");
      fireEvent.click(toggle);
      await waitFor(async () => {
        const tsk = await client.arcs.task.retrieve(a.key);
        expect(tsk?.config.autoStart).toBe(true);
        expect(tsk?.rack).toBe(rck.key);
      });
      await waitFor(() => expect(toggle.textContent).toBe("On"));
    });
  });
});
