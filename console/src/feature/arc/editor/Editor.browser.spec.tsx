// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, channel, DataType, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Code, Panel as PlutoPanel } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { Suspense } from "react";
import { describe, expect, it } from "vitest";

import { Editor } from "@/feature/arc/editor";
import { CSS } from "@/platform/css";
import { createResourceTab } from "@/platform/panel/testutil";
import { createTaskStatus, getControlsFrame } from "@/platform/task/testutil";
import {
  createConsoleWrapper,
  findIconButton,
  getBySelector,
  getIconButton,
  renderSuspended,
} from "@/testutil";

const client = createTestClient();

const { Content } = Editor.TABS[arc.TYPE_RESOURCE_ID.type];

await Content.preload();

// Monaco loads its whole runtime on the first editor of the page.
const MONACO_TIMEOUT = 60_000;

const SCROLLBAR = ".monaco-editor .editor-scrollable > .scrollbar.horizontal";

// Taller than a short pane once it is expanded, as a compile error with a trace is.
const LONG_STATUS = "The task could not start on the Driver. ".repeat(100);

interface Pane {
  key: arc.Key;
  controls: HTMLElement;
  /** How far the bottom of the controls is above the bottom of the pane. */
  bottomGap: () => number;
  container: HTMLElement;
}

const renderPane = async (
  source: arc.New["source"],
  width: number,
  height: number,
  message: string = "The task stopped. ".repeat(30),
): Promise<Pane> => {
  const { key } = await client.arcs.create({
    name: uniqueName("arc"),
    type: "automation",
    source,
  });
  const rck = await client.racks.create({
    name: uniqueName("rack"),
    integrations: ["arc"],
  });
  const tsk = await client.arcs.updateTask(key, { rack: rck.key });
  if (tsk == null) throw new Error("expected a deployment task");
  await client.statuses.set(
    createTaskStatus({
      owner: task.resourceID(tsk.key),
      message,
      details: { running: true, configHash: tsk.configHash, rack: tsk.rack },
    }),
  );
  const { wrapper } = await createConsoleWrapper({ client });
  const { panelKey, tabKey } = await createResourceTab(client, arc.resourceID(key));
  const { container } = await renderSuspended(
    <Code.Provider>
      <PlutoPanel.Scope.Provider value={panelKey}>
        <PlutoPanel.TabScope.Provider value={tabKey}>
          <div
            className={CSS.B("arc")}
            style={{
              position: "relative",
              display: "flex",
              flexDirection: "column",
              width,
              height,
            }}
          >
            <Suspense fallback={null}>
              <Content />
            </Suspense>
          </div>
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>
    </Code.Provider>,
    { wrapper },
  );
  await findIconButton(container, "stop");
  const controls = getControlsFrame(container);
  const pane = getBySelector<HTMLElement>(container, ".console-arc");
  const bottomGap = (): number =>
    pane.getBoundingClientRect().bottom - controls.getBoundingClientRect().bottom;
  return { key, container, controls, bottomGap };
};

const TEXT: arc.New["source"] = {
  mode: "text",
  text: { raw: `// ${"long line ".repeat(60)}` },
};

const expand = async (controls: HTMLElement): Promise<void> => {
  const { height } = controls.getBoundingClientRect();
  fireEvent.click(getBySelector(controls, ".console-task-status"));
  await expect
    .poll(() => controls.getBoundingClientRect().height)
    .toBeGreaterThan(height);
};

describe("Arc editor units", { timeout: MONACO_TIMEOUT }, () => {
  it("should take the numbers to be in the unit that the channel has now", async () => {
    const [input, out] = await client.channels.create([
      {
        name: uniqueName("pressure"),
        dataType: DataType.FLOAT32,
        virtual: true,
        unit: "psi",
      },
      { name: uniqueName("high"), dataType: DataType.BOOLEAN, virtual: true },
    ]);
    const { container, key } = await renderPane(
      { mode: "text", text: { raw: `${input.handle} > 50 -> ${out.handle}` } },
      900,
      600,
    );
    await expect
      .poll(async () => (await client.arcs.retrieve(key)).reads)
      .toContain(input.key);
    expect(screen.queryByText(/^Numbers for/)).toBeNull();
    await client.channels.dispatch(input.key, [channel.setUnit({ unit: "bar" })]);
    await screen.findByText(
      `Numbers for ${input.name} are in psi. The channel is in bar now.`,
    );
    fireEvent.click(within(container).getByRole("button", { name: "Use bar" }));
    await waitFor(() => expect(screen.queryByText(/^Numbers for/)).toBeNull());
    await expect.poll(async () => (await client.arcs.retrieve(key)).units).toEqual([]);
  });
});

describe("Arc editor layout", { timeout: MONACO_TIMEOUT }, () => {
  it.each([500, 900])(
    "should keep the horizontal scrollbar above the task controls at %i px",
    async (width) => {
      const { container, controls } = await renderPane(TEXT, width, 1200);
      await expect
        .poll(() => container.querySelector(SCROLLBAR), { timeout: MONACO_TIMEOUT })
        .not.toBeNull();
      const gap = (): number =>
        controls.getBoundingClientRect().top -
        getBySelector(container, SCROLLBAR).getBoundingClientRect().bottom;
      await expect.poll(gap).toBeGreaterThan(0);
      await expand(controls);
      await expect.poll(gap).toBeGreaterThan(0);
    },
  );

  it.each([500, 900])(
    "should keep the stop button in a short pane with a long status at %i px",
    async (width) => {
      const { container, controls, bottomGap } = await renderPane(
        TEXT,
        width,
        300,
        LONG_STATUS,
      );
      await expect
        .poll(() => container.querySelector(SCROLLBAR), { timeout: MONACO_TIMEOUT })
        .not.toBeNull();
      await expand(controls);
      expect(bottomGap()).toBeGreaterThan(0);
      const stop = getIconButton(container, "stop").getBoundingClientRect();
      const frame = controls.getBoundingClientRect();
      expect(stop.bottom).toBeLessThanOrEqual(frame.bottom);
      expect(stop.top).toBeGreaterThanOrEqual(frame.top);
      const top = document.elementFromPoint(frame.left + 40, frame.top + 3);
      expect(controls.contains(top)).toBe(true);
    },
  );

  it("should keep the controls of a graph Arc at the bottom of the pane", async () => {
    const { bottomGap } = await renderPane({ mode: "graph" }, 900, 600);
    expect(bottomGap()).toBeGreaterThan(0);
    expect(bottomGap()).toBeLessThan(20);
  });
});
