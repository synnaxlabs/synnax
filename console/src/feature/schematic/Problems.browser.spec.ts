// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  connection,
  DataType,
  panel,
  schematic,
  task,
} from "@synnaxlabs/client";
import { createRunningRack } from "@synnaxlabs/client/testutil";
import { Schematic as PSchematic } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Schematic } from "@/feature/schematic";
import {
  client,
  getElement,
  preloadTab,
  renderSchematic,
  STUB_REGISTRY,
} from "@/feature/schematic/testutil";
import { Session } from "@/session";

const { Content } = Schematic.TABS[schematic.TYPE_RESOURCE_ID.type];

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

const FADED = "pluto-schematic__node--faded";

const createSensor = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("pressure"),
    dataType: DataType.FLOAT32,
    virtual: true,
  });

const createReadout = (key: string, ch: channel.Channel, y: number): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    name: key,
    position: { x: 0, y },
    config: PSchematic.Node.createConfig({ variant: "readout", channel: ch.key }),
  });

/** @returns a failed task that writes the channel, on a rack whose Driver runs. */
const createFailedTask = async (ch: channel.Channel): Promise<task.Task> => {
  const host = await createRunningRack(client);
  const created = await host.createTask({
    name: uniqueName("sensors"),
    type: "labjack_read",
    config: { channels: [{ type: "analog", key: "0", channel: ch.key, port: "AIN0" }] },
  });
  await client.statuses.set<task.StatusDetailsZodObject>({
    owner: task.resourceID(created.key),
    name: created.name,
    variant: "error",
    message: "Lost connection",
    details: { running: false, cmd: "", configHash: "" },
  });
  return created;
};

/** Renders PT-1, which a failed task feeds, and PT-2, which nothing feeds. */
const renderProblems = async (editable = false) => {
  const [fed, unfed] = await Promise.all([createSensor(), createSensor()]);
  const writer = await createFailedTask(fed);
  const rendered = await renderSchematic(Content, {
    schematic: {
      nodes: [createReadout("PT-1", fed, 0), createReadout("PT-2", unfed, 200)],
    },
    additionalRegistry: STUB_REGISTRY,
    sessionState: { editable },
    visible: true,
    connectionStatus: CONNECTED,
  });
  const { store, key } = rendered;
  const setEditable = (editable: boolean): void =>
    act(() => {
      store.dispatch(Session.Schematic.setEditable({ key, editable }));
    });
  return { ...rendered, writer, setEditable };
};

const findCount = async (): Promise<HTMLElement> =>
  await screen.findByRole("button", { name: "2 data problems" }, { timeout: 5000 });

const findLine = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("button", { name: new RegExp(name) });

const queryDialog = (): HTMLElement | null =>
  document.querySelector(".console-problems__dialog");

const isFaded = (key: string): boolean =>
  getElement(key).matches(`.${FADED}, :has(.${FADED})`);

await preloadTab();

describe("Problems", () => {
  // The pointer can rest where the count mounts, from the spec before this one.
  beforeEach(async () => await userEvent.unhover(document.body));

  it("should list each cause with its symbols while the pointer is on the count", async () => {
    const { writer } = await renderProblems();
    const count = await findCount();
    expect(queryDialog()).toBeNull();
    await userEvent.hover(count);
    const failed = await findLine(writer.name);
    expect(screen.getByRole("dialog", { name: "Data problems" })).toContainElement(
      failed,
    );
    expect(failed.textContent).toContain("Lost connection");
    expect(within(failed).getByText("1")).toBeTruthy();
    expect((await findLine("No data yet")).textContent).toContain("PT-2");
    await userEvent.hover(getElement("PT-1"));
    await waitFor(() => expect(queryDialog()).toBeNull());
  });

  it("should keep the list open after a click until Escape, and take the focus back", async () => {
    const { writer } = await renderProblems();
    const count = await findCount();
    await userEvent.click(count);
    await findLine(writer.name);
    await userEvent.hover(getElement("PT-1"));
    // The tooltip opens later than a list that no click holds open would close.
    await screen.findByText("Stale timeout");
    expect(queryDialog()).not.toBeNull();
    (await findLine(writer.name)).focus();
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(queryDialog()).toBeNull());
    expect(document.activeElement).toBe(count);
  });

  it("should fade the symbols that the cause under the pointer does not touch", async () => {
    const { writer } = await renderProblems();
    await userEvent.hover(await findCount());
    const line = await findLine(writer.name);
    expect(isFaded("PT-2")).toBe(false);
    await userEvent.hover(line);
    await waitFor(() => expect(isFaded("PT-2")).toBe(true));
    expect(isFaded("PT-1")).toBe(false);
    await userEvent.hover(getElement("PT-1"));
    await waitFor(() => expect(isFaded("PT-2")).toBe(false));
  });

  it("should open the task of the line a person clicks", async () => {
    const { writer, store } = await renderProblems();
    await userEvent.hover(await findCount());
    await userEvent.click(await findLine(writer.name));
    await waitFor(() => expect(queryDialog()).toBeNull());
    await waitFor(async () => {
      const key = Session.Panel.selectSelected(store.getState());
      if (key == null) throw new Error("no panel is open");
      const { root } = await client.panels.retrieve(key);
      expect(panel.findTabByResource(root, task.resourceID(writer.key))).toBeDefined();
    });
  });

  it("should sit under the toolbar at its right edge and stay when it fades", async () => {
    const { result } = await renderProblems();
    const count = (await findCount()).getBoundingClientRect();
    const controls = result.container.querySelector(".console-controls");
    if (controls == null) throw new Error("no toolbar");
    const toolbar = controls.getBoundingClientRect();
    expect(count.top).toBeGreaterThan(toolbar.bottom);
    expect(Math.abs(count.right - toolbar.right)).toBeLessThan(1);
    // The pointer is off the view, so its toolbar has faded out.
    result.container.classList.add("lyra-tabs__content");
    await expect.poll(() => getComputedStyle(controls.children[0]).opacity).toBe("0");
    const pinned = (await findCount()).closest(".console-controls--pinned");
    if (pinned == null) throw new Error("the count is not pinned");
    expect(getComputedStyle(pinned).opacity).toBe("1");
  });

  it("should not open its list by itself when the problems come back", async () => {
    const { setEditable } = await renderProblems();
    await userEvent.click(await findCount());
    await waitFor(() => expect(queryDialog()).not.toBeNull());
    setEditable(true);
    await waitFor(() => expect(queryDialog()).toBeNull());
    setEditable(false);
    await findCount();
    expect(queryDialog()).toBeNull();
  });

  it("should count the lines of a pipe as one symbol", async () => {
    const unfed = await createSensor();
    const symbol = (key: string, name: string, x: number): schematic.Node =>
      schematic.nodeZ.parse({
        key,
        position: { x, y: 0 },
        config: PSchematic.Node.createConfig({
          variant: "symbol",
          spec: { type: "builtin", name },
        }),
      });
    const line = (key: string, source: string, target: string): schematic.Edge =>
      schematic.edgeZ.parse({
        key,
        source: { node: source, param: "2" },
        target: { node: target, param: "1" },
        config: {
          variant: "pipe",
          states: [{ key: "flow", source: { type: "channel", key: unfed.key } }],
        },
      });
    await renderSchematic(Content, {
      schematic: {
        nodes: [
          symbol("left", "valve", 0),
          symbol("tee", "t_junction", 160),
          symbol("right", "valve", 400),
        ],
        edges: [line("a", "left", "tee"), line("b", "tee", "right")],
      },
      additionalRegistry: STUB_REGISTRY,
      sessionState: { editable: false },
      visible: true,
      connectionStatus: CONNECTED,
    });
    const count = await screen.findByRole(
      "button",
      { name: "1 data problem" },
      { timeout: 5000 },
    );
    await userEvent.hover(count);
    const cause = await findLine("No data yet");
    expect(within(cause).getByText("1")).toBeTruthy();
    expect(cause.textContent).toContain(unfed.name);
  });

  describe("symbols with no channel", () => {
    const createGauge = (key: string, y: number): schematic.Node =>
      schematic.nodeZ.parse({
        key,
        name: key,
        position: { x: 0, y },
        config: PSchematic.Node.createConfig({ variant: "gauge" }),
      });

    const renderGauges = async (...nodes: schematic.Node[]): Promise<void> => {
      await renderSchematic(Content, {
        schematic: { nodes: [createGauge("PT-3", 200), ...nodes] },
        additionalRegistry: STUB_REGISTRY,
        sessionState: { editable: false },
        visible: true,
        connectionStatus: CONNECTED,
      });
    };

    const findCountOf = async (name: string): Promise<HTMLElement> =>
      await screen.findByRole("button", { name }, { timeout: 5000 });

    it("should count in gray while no data is lost", async () => {
      await renderGauges(createGauge("PT-4", 400));
      const count = await findCountOf("1 data problem");
      expect(count.classList).not.toContain("lyra--status-warning");
      await userEvent.hover(count);
      const line = await findLine("No channel set");
      expect(within(line).getByText("2")).toBeTruthy();
      expect(line.querySelector(".lyra--status-warning")).toBeNull();
    });

    it("should come after lost data, and leave the count yellow", async () => {
      await renderGauges(
        createGauge("PT-4", 400),
        createReadout("PT-1", await createSensor(), 0),
      );
      const count = await findCountOf("2 data problems");
      expect(count.classList).toContain("lyra--status-warning");
      await userEvent.hover(count);
      await findLine("No channel set");
      const lines = within(queryDialog()!).getAllByRole("button");
      expect(lines.map(({ textContent }) => textContent)).toEqual([
        expect.stringContaining("No data yet"),
        expect.stringContaining("No channel set"),
      ]);
    });
  });

  it("should show no count while a person edits the schematic", async () => {
    const { setEditable } = await renderProblems();
    // The view knows its problems now, so only the edit can hide the count.
    const count = await findCount();
    setEditable(true);
    await waitFor(() => expect(count).not.toBeInTheDocument());
    expect(screen.queryByRole("button", { name: /data problem/ })).toBeNull();
  });

  it("should show no count in a schematic that opens for edits", async () => {
    await renderProblems(true);
    // A schematic that opens later shows its count, so this one had the time to.
    const { result } = await renderProblems();
    await within(result.container).findByRole(
      "button",
      { name: "2 data problems" },
      { timeout: 5000 },
    );
    result.unmount();
    expect(screen.queryByRole("button", { name: /data problem/ })).toBeNull();
  });
});
