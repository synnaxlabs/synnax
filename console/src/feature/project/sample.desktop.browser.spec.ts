// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type arc,
  type lineplot,
  type panel,
  project,
  rack,
  type schematic,
  task,
  TimeStamp,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id, type timer } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Project } from "@/feature/project";
import { create, type CreateOptions, exists, KEYS } from "@/feature/project/sample";
import sequence from "@/feature/project/sampleSequence.arc?raw";
import simulator from "@/feature/project/sampleSimulator.arc?raw";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { MemoryKV, type TestStore } from "@/testutil";

const client = createTestClient();

const CONFIRM = "Are you sure you want to reset the sample project?";

interface Sample {
  project: project.Key;
  panel: panel.Key;
  schematic: schematic.Key;
  linePlot: lineplot.Key;
  arcs: arc.Key[];
}

const resourceKeys = (node: panel.Node): string[] => {
  if (node.variant !== "leaf") throw new Error("expected a leaf");
  return node.tabs.flatMap((tab) =>
    tab.variant === "resource" ? [tab.resource.key] : [],
  );
};

const retrieveSample = async (key: project.Key): Promise<Sample> => {
  const panels = await client.panels.retrieve({ projects: [key] });
  expect(panels).toHaveLength(1);
  const { key: panelKey, root } = panels[0];
  if (root.variant !== "split" || root.first.variant !== "split")
    throw new Error("expected a split panel");
  const [sch] = resourceKeys(root.first.first);
  const [plot] = resourceKeys(root.first.last);
  return {
    project: key,
    panel: panelKey,
    schematic: sch,
    linePlot: plot,
    arcs: resourceKeys(root.last),
  };
};

const retrieveSequence = async (sample: Sample): Promise<arc.Arc> => {
  const arcs = await client.arcs.retrieve(sample.arcs);
  const sequence = arcs.find((a) => a.name === "Press sequence");
  if (sequence == null) throw new Error("expected a Press sequence");
  return sequence;
};

describe("Sample project", () => {
  let created: Sample | undefined;

  const waitForSample = async (store: TestStore): Promise<Sample> => {
    await waitFor(() =>
      expect(Session.Project.selectOptionalSelected(store.getState())).toBeDefined(),
    );
    created = await retrieveSample(Session.Project.selectSelected(store.getState()));
    return created;
  };

  const openFromPalette = async (store?: TestStore) => {
    const palette = await renderPalette({ commands: Project.COMMANDS, client, store });
    // An open reports nothing when it finishes, but its last step takes the schematic
    // out of edit mode. Marking the schematic editable first makes that step a signal.
    const open = async () => {
      if (created != null)
        palette.store.dispatch(
          Session.Schematic.setEditable({ key: created.schematic, editable: true }),
        );
      await palette.openCommandPalette();
      await palette.selectCommand("Open sample project");
    };
    // A spec that opens again waits for the open to finish, so no open outlives it.
    const waitForOpened = async (sample: Sample) =>
      await waitFor(() =>
        expect(
          documentIn(
            palette.store.getState()[Session.Schematic.SLICE_NAME],
            sample.schematic,
          )?.editable,
        ).toBe(false),
      );
    await open();
    const sample = await waitForSample(palette.store);
    return { store: palette.store, sample, open, waitForOpened };
  };

  afterEach(async () => {
    if (created == null) return;
    await client.arcs.delete(created.arcs);
    await client.panels.delete(created.panel);
    await client.schematics.delete(created.schematic);
    await client.linePlots.delete(created.linePlot);
    await client.projects.delete(created.project);
    created = undefined;
  });

  it("should open the schematic out of edit mode after the project loads", async () => {
    const { store, sample } = await openFromPalette(
      await Session.createStore({
        enablePrerender: false,
        openKV: () => new MemoryKV(),
      }),
    );
    await waitFor(() =>
      expect(Session.Persist.selectSwapping(store.getState())).toBe(false),
    );
    expect(
      documentIn(store.getState()[Session.Schematic.SLICE_NAME], sample.schematic)
        ?.editable,
    ).toBe(false);
  });

  it("should open bound to the sample channels", async () => {
    const { sample } = await openFromPalette();
    expect((await client.projects.retrieve({ key: sample.project })).name).toBe(
      "Sample project",
    );
    const names = ["sample_tank_pt", "sample_press_vlv_cmd", "sample_press_vlv_state"];
    const channels = await client.channels.retrieve(names);
    const [pt, cmd, state] = names.map(
      (name) => channels.find((ch) => ch.name === name)?.key,
    );
    const configs = client.schematics.configsOf(
      await client.schematics.retrieve({ key: sample.schematic }),
    );
    expect(configs.press_vlv).toMatchObject({
      variant: "symbol",
      spec: { type: "builtin", name: "valve" },
      states: [
        { key: "active", source: { type: "channel", key: state, command: cmd } },
      ],
    });
    expect(configs.tank).toMatchObject({ variant: "tank", channel: pt });
    expect(configs.tank_pt).toMatchObject({ variant: "readout", channel: pt });
    const plot = await client.linePlots.retrieve({ key: sample.linePlot });
    expect(plot.channels.x1).toBeUndefined();
    expect(plot.channels.y1).toEqual([pt]);
    expect(sample.arcs).toHaveLength(2);
  });

  it("should pressurize after a Start at the schematic authority", async () => {
    await openFromPalette();
    const writer = await client.openWriter({
      start: TimeStamp.now(),
      channels: [
        "sample_start_cmd",
        "sample_abort_cmd",
        "sample_press_vlv_cmd",
        "sample_vent_vlv_cmd",
      ],
      authorities: 1,
    });
    const streamer = await client.openStreamer(["sample_tank_pt"]);
    try {
      await writer.write("sample_start_cmd", 1);
      let pressure = 0;
      while (pressure < 50) {
        const frame = await streamer.read();
        pressure = Number(frame.get("sample_tank_pt").at(-1));
      }
      expect(pressure).toBeGreaterThanOrEqual(50);
    } finally {
      streamer.close();
      await writer.close();
    }
  });

  it("should vent on an Abort while an operator holds the vent valve", async () => {
    await openFromPalette();
    // The strongest hold an operator can take is absolute control.
    const operator = await client.openWriter({
      start: TimeStamp.now(),
      channels: ["sample_start_cmd", "sample_abort_cmd", "sample_vent_vlv_cmd"],
      authorities: [1, 1, 255],
    });
    const streamer = await client.openStreamer([
      "sample_press_vlv_state",
      "sample_vent_vlv_state",
    ]);
    const waitForOpen = async (valve: string): Promise<void> => {
      let state = 0;
      while (state !== 1) state = Number((await streamer.read()).get(valve).at(-1));
    };
    try {
      await operator.write("sample_vent_vlv_cmd", 0);
      await operator.write("sample_start_cmd", 1);
      await waitForOpen("sample_press_vlv_state");
      await operator.write("sample_abort_cmd", 1);
      await waitForOpen("sample_vent_vlv_state");
    } finally {
      streamer.close();
      await operator.close();
    }
  });

  it("should reset the sample after the user confirms", async () => {
    const renamed = `My tank ${id.create()}`;
    const { sample, open, waitForOpened } = await openFromPalette();
    const sequence = await retrieveSequence(sample);
    await client.projects.rename(sample.project, renamed);
    await client.schematics.rename(sample.schematic, "My schematic");
    await client.arcs.rename(sequence.key, "My sequence");
    await open();
    expect(await screen.findByText(CONFIRM)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    await waitFor(async () => {
      expect((await client.projects.retrieve({ key: sample.project })).name).toBe(
        "Sample project",
      );
      expect((await client.schematics.retrieve(sample.schematic)).name).toBe("Tank");
      expect((await client.arcs.retrieve(sequence.key)).name).toBe("Press sequence");
    });
    await waitForOpened(sample);
    expect((await retrieveSample(sample.project)).arcs).toEqual(sample.arcs);
  });

  it("should reset the sample while another project holds its name", async () => {
    const renamed = `My tank ${id.create()}`;
    const { sample, open, waitForOpened } = await openFromPalette();
    await client.projects.rename(sample.project, renamed);
    const holder = await client.projects.create({ name: "Sample project" });
    try {
      await client.schematics.rename(sample.schematic, "My schematic");
      await open();
      fireEvent.click(await screen.findByRole("button", { name: "Reset" }));
      await waitForOpened(sample);
      expect((await client.schematics.retrieve(sample.schematic)).name).toBe("Tank");
      expect((await client.projects.retrieve({ key: sample.project })).name).toBe(
        renamed,
      );
    } finally {
      await client.projects.delete(holder.key);
    }
  });

  it("should keep the visualizations that the user added on a reset", async () => {
    const { sample, open, waitForOpened } = await openFromPalette();
    const own = await client.linePlots.create({
      project: sample.project,
      name: "My plot",
    });
    try {
      await open();
      fireEvent.click(await screen.findByRole("button", { name: "Reset" }));
      await waitForOpened(sample);
      await waitFor(async () => {
        const plots = await client.linePlots.retrieve({ projects: [sample.project] });
        expect(plots.map(({ key }) => key).sort()).toEqual(
          [own.key, sample.linePlot].sort(),
        );
      });
    } finally {
      await client.linePlots.delete(own.key);
    }
  });

  it("should keep the sample when the user cancels the reset", async () => {
    const renamed = `My tank ${id.create()}`;
    const { sample, open } = await openFromPalette();
    await client.projects.rename(sample.project, renamed);
    await open();
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByText(CONFIRM)).toBeNull());
    // A wrong reset renames the project before a second confirm can show.
    await open();
    expect(await screen.findByText(CONFIRM)).toBeTruthy();
    expect((await client.projects.retrieve({ key: sample.project })).name).toBe(
      renamed,
    );
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByText(CONFIRM)).toBeNull());
  });

  it("should restart a running test on a reset", async () => {
    const { sample, open, waitForOpened } = await openFromPalette();
    const writer = await client.openWriter({
      start: TimeStamp.now(),
      channels: ["sample_start_cmd"],
      authorities: 1,
    });
    const streamer = await client.openStreamer(["sample_tank_pt"]);
    const readPressure = async (): Promise<number> =>
      Number((await streamer.read()).get("sample_tank_pt").at(-1));
    try {
      await writer.write("sample_start_cmd", 1);
      let pressure = 0;
      while (pressure < 50) pressure = await readPressure();
      await open();
      fireEvent.click(await screen.findByRole("button", { name: "Reset" }));
      // The simulator starts with an empty tank.
      while (pressure !== 0) pressure = await readPressure();
      await waitForOpened(sample);
    } finally {
      streamer.close();
      await writer.close();
    }
  });

  it("should move the schematic out of its group on a reset", async () => {
    const { sample, open, waitForOpened } = await openFromPalette();
    const folder = await client.groups.create({
      parent: project.resourceID(sample.project),
      name: "Folder",
    });
    await client.batch.send(
      client.schematics.setGroupRequest(sample.schematic, folder.key),
    );
    await open();
    fireEvent.click(await screen.findByRole("button", { name: "Reset" }));
    await waitFor(async () =>
      expect(
        (await client.schematics.retrieve(sample.schematic)).group,
      ).toBeUndefined(),
    );
    await waitForOpened(sample);
    await client.groups.delete(folder.key);
  });

  it("should relink the schematic and plot after a project delete", async () => {
    const { sample, open, waitForOpened } = await openFromPalette();
    await client.projects.delete(sample.project);
    await open();
    await waitFor(async () => {
      const schematics = await client.schematics.retrieve({
        projects: [sample.project],
      });
      const plots = await client.linePlots.retrieve({ projects: [sample.project] });
      expect(schematics.map(({ key }) => key)).toContain(sample.schematic);
      expect(plots.map(({ key }) => key)).toContain(sample.linePlot);
    });
    await waitForOpened(sample);
  });
});

const NOT_READY = "The Driver is not ready. Try again in a moment.";

/** A timer that expires only when a spec expires it. */
const manualTimer = () => {
  const { promise: started, resolve: onStart } = Promise.withResolvers<void>();
  const { promise: expired, resolve: expire } = Promise.withResolvers<void>();
  let starts = 0;
  const start: timer.Start = () => {
    starts++;
    onStart();
    return { expired, cancel: () => {} };
  };
  return { start, started, expire, starts: () => starts };
};

/**
 * Plays a Driver on a rack of its own. As the real one does, it loses each command sent
 * before its first running status, and it answers each later start.
 */
const openDriver = async (integrations: rack.Integration[] = ["arc"]) => {
  const r = await client.racks.create({ name: `Driver ${id.create()}`, integrations });
  const commands = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  let running = false;
  const lost: string[] = [];
  const started: string[] = [];
  const run = async (): Promise<void> => {
    while (true) {
      const frame = await commands.read();
      for (const cmd of frame.get(task.COMMAND_CHANNEL_NAME).parseJSON(task.commandZ)) {
        const [t] = await client.tasks.retrieve({ key: { eq: cmd.task } });
        if (t?.rack !== r.key) continue;
        if (!running) lost.push(cmd.type);
        else if (cmd.type === "start") {
          started.push(t.name);
          await client.statuses.set({
            owner: t.resourceID,
            name: t.name,
            variant: "success",
            message: "Started task",
            details: { task: t.key, rack: r.key, running: true, cmd: cmd.key },
          });
        }
      }
    }
  };
  // The read fails once the spec closes the stream.
  const done = run().catch(() => {});
  /** Writes the status of the rack, as a heartbeat does. */
  const report = async (
    stat: Partial<rack.Status> & { details: rack.StatusDetails },
  ): Promise<void> => {
    await client.statuses.set({
      name: r.name,
      variant: "success",
      message: "Driver is running",
      time: TimeStamp.now(),
      ...stat,
      owner: rack.resourceID(r.key),
    });
  };
  return {
    key: r.key,
    lost,
    started,
    report,
    beat: async () => {
      running = true;
      await report({ details: { running: true } });
    },
    close: async () => {
      commands.close();
      await done;
    },
  };
};

describe("create", () => {
  let driver: Awaited<ReturnType<typeof openDriver>>;

  const open = async (options: Partial<CreateOptions>) =>
    await create(client, { simulator, sequence }, { driver: driver.key, ...options });

  afterEach(async () => {
    await driver.close();
    await client.arcs.delete([KEYS.simulator, KEYS.sequence]);
    await client.panels.delete(KEYS.panel);
    await client.schematics.delete(KEYS.schematic);
    await client.linePlots.delete(KEYS.linePlot);
    await client.projects.delete(KEYS.project);
    await client.racks.delete(driver.key);
  });

  it("should start the programs only after the Driver reports that it runs", async () => {
    driver = await openDriver();
    await driver.report({
      variant: "loading",
      message: "Driver is starting",
      details: { running: false },
    });
    const limit = manualTimer();
    const opened = open({ startTimer: limit.start });
    void limit.started.then(driver.beat);
    await opened;
    expect(driver.lost).toEqual([]);
    expect(driver.started).toEqual(["Tank simulator", "Press sequence"]);
    expect(limit.starts()).toBe(1);
  });

  it("should start the programs when the Driver already runs", async () => {
    driver = await openDriver();
    await driver.beat();
    await open({ startTimer: manualTimer().start });
    expect(driver.started).toEqual(["Tank simulator", "Press sequence"]);
  });

  it.each<Pick<rack.Status, "variant" | "message">>([
    { variant: "loading", message: "Driver is starting" },
    { variant: "warning", message: "Driver not running" },
  ])("should wait for the limit while the rack shows $message", async (stat) => {
    driver = await openDriver();
    await driver.report({ ...stat, details: { running: false } });
    const limit = manualTimer();
    const failed = expect(open({ startTimer: limit.start })).rejects.toThrow(NOT_READY);
    await limit.started;
    // A second report makes the wait read the status again before the limit.
    await driver.report({ ...stat, details: { running: false } });
    await client.racks.retrieve(driver.key);
    limit.expire();
    await failed;
    expect(await exists(client)).toBe(false);
  });

  it.each<Pick<rack.Status, "variant" | "message"> & rack.StatusDetails>([
    { variant: "disabled", message: "Driver disabled", running: false },
    { variant: "error", message: "Driver needs an update", running: true },
  ])("should fail at once with the status $message", async ({ running, ...stat }) => {
    driver = await openDriver();
    await driver.report({ ...stat, details: { running } });
    await expect(open({ startTimer: manualTimer().start })).rejects.toThrow(
      stat.message,
    );
    expect(await exists(client)).toBe(false);
  });

  it("should fail when the running Driver has no Arc integration", async () => {
    driver = await openDriver([]);
    await driver.beat();
    await expect(open({ startTimer: manualTimer().start })).rejects.toThrow(
      "No Driver can run Arc programs",
    );
  });
});
