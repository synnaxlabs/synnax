// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  arc,
  channel,
  type connection,
  DataType,
  lineplot,
  NotFoundError,
  panel,
  project,
  query,
  rack,
  ranger,
  type resource,
  status,
  type Synnax as Client,
  task,
  user,
} from "@synnaxlabs/client";
import {
  type BuiltinRole,
  createPanelProject,
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { id } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  afterEach,
  assert,
  beforeAll,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";
import { userEvent } from "vitest/browser";

import { EtherCAT } from "@/feature/ethercat";
import {
  createBusSlave,
  createMaster,
  STATUS_ENTRY,
} from "@/feature/ethercat/testutil";
import { LabJack } from "@/feature/labjack";
import {
  createAnalogReadChannel,
  createLabJackDevice,
} from "@/feature/labjack/testutil";
import { NI } from "@/feature/ni";
import { createHardware, createNIDevice } from "@/feature/ni/task/testutil";
import { ProbeMosaic } from "@/feature/panel/testutil";
import { Task } from "@/feature/task";
import { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { createIntegerCopier } from "@/platform/arc/testutil";
import { Device } from "@/platform/device";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import {
  awaitCommand,
  awaitTaskResourceTab,
  type CreatedPanel,
  createSelectedPanel,
  createTaskStatus,
} from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";
import {
  awaitTextEditing,
  CaptureStatuses,
  type CaptureStatusesProps,
  commitTextEdit,
  createConsoleWrapper,
  getBySelector,
  getIconButton,
  HaulProvider,
  openContextMenu,
  queryIconButton,
  resolveFocusedTab,
  selectTestProject,
  UNREACHABLE_STATUS,
} from "@/testutil";

const client = createTestClient();

interface CreateTaskOptions {
  config?: Record<string, unknown>;
  running?: boolean;
  type?: string;
  drifted?: boolean;
  project?: project.Key;
}

const createdTasks: task.Key[] = [];
const createdRacks: number[] = [];
const createdArcs: arc.Key[] = [];
// The tasks of the running test, Arc tasks included.
const testTasks: task.Key[] = [];
// No Driver runs the tasks that a spec marks running, so a delete would wait out the
// Core's stop timeout unless they report stopped first.
const runningTasks = new Set<task.Key>();

// Deletion tests already removed their task, so a NotFound here is expected.
const ignoreNotFound = (err: unknown) => {
  if (!NotFoundError.matches(err)) console.error(err);
};

afterEach(async () => {
  testTasks.splice(0);
  const running = [...runningTasks];
  runningTasks.clear();
  if (running.length > 0)
    await client.statuses.set(
      running.map((key) => createTaskStatus({ owner: task.resourceID(key) })),
    );
  await client.arcs.delete(createdArcs.splice(0)).catch(ignoreNotFound);
  await client.tasks.delete(createdTasks.splice(0)).catch(ignoreNotFound);
  await client.racks.delete(createdRacks.splice(0)).catch(ignoreNotFound);
});

const setRunning = async (t: task.Task, running: boolean, drifted = false) => {
  if (running) runningTasks.add(t.key);
  else runningTasks.delete(t.key);
  await client.statuses.set(
    createTaskStatus({
      owner: task.resourceID(t.key),
      details: {
        running,
        configHash: drifted ? "stale" : t.configHash,
        rack: t.rack,
      },
    }),
  );
};

const createTask = async ({
  config = {},
  running,
  type = NI.Task.ANALOG_READ_TYPE,
  drifted,
  project,
}: CreateTaskOptions = {}) => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  createdRacks.push(rack.key);
  const t = await rack.createTask({
    name: uniqueName("task"),
    type,
    config,
    project,
  });
  createdTasks.push(t.key);
  testTasks.push(t.key);
  if (running != null) await setRunning(t, running, drifted);
  return t;
};

// A digital write task on a device with hardware, one channel per line of port 0, as
// the form leaves it before its first deploy.
const createDigitalWrite = async (
  ...lines: number[]
): Promise<task.Task<NI.Task.DigitalWriteSchemas>> => {
  const dev = await createNIDevice(client, { hardware: createHardware() });
  const t = await client.tasks.create(
    {
      name: uniqueName("task"),
      type: NI.Task.DIGITAL_WRITE_TYPE,
      config: {
        ...NI.Task.DIGITAL_WRITE_SCHEMAS.config.parse({}),
        channels: lines.map((line) => ({
          ...NI.Task.createDOChannel(),
          key: id.create(),
          device: dev.key,
          port: 0,
          line,
        })),
      },
    },
    NI.Task.DIGITAL_WRITE_SCHEMAS,
  );
  createdTasks.push(t.key);
  testTasks.push(t.key);
  return t;
};

const createLabJackRead = async (): Promise<task.Task> => {
  const t = await client.tasks.create({
    name: uniqueName("task"),
    type: LabJack.Task.READ_TYPE,
    config: LabJack.Task.READ_SCHEMAS.config.parse({}),
  });
  createdTasks.push(t.key);
  testTasks.push(t.key);
  return t;
};

// A read task whose deploy stops the automation arc from starting again.
const createStoppingRead = async (): Promise<{ arc: arc.Arc; read: task.Task }> => {
  const { arc: copier, input } = await createIntegerCopier();
  createdArcs.push(copier.key);
  const { key: device } = await createLabJackDevice(client);
  const read = await client.tasks.create({
    name: uniqueName("task"),
    type: LabJack.Task.READ_TYPE,
    config: LabJack.Task.READ_SCHEMAS.config.parse({
      device,
      channels: [createAnalogReadChannel("AIN0", { channel: input.key })],
    }),
  });
  createdTasks.push(read.key);
  testTasks.push(read.key);
  return { arc: copier, read };
};

const isTaskType = ({ type, key }: resource.ID): boolean =>
  type === task.TYPE_RESOURCE_ID.type && key === task.TYPE_RESOURCE_ID.key;

// The toolbar lists every task its user can read, and other spec files leave tasks on
// the Core. The policies of a built-in role, with the reading of tasks narrowed to the
// tasks of the test, show the same rows on any Core.
const createTestTasksClient = async (roleName: BuiltinRole): Promise<Client> => {
  const roles = await client.access.roles.retrieve({});
  const role = roles.find((r) => r.name === roleName);
  assertDefined(role, `no built-in role named ${roleName}`);
  const policies = await client.access.policies.retrieve({ roles: [role.key] });
  return await createTestClientWithPolicy(
    client,
    policies.flatMap(({ objects, actions }) => {
      const name = uniqueName("policy");
      if (!objects.some(isTaskType)) return [{ name, objects, actions }];
      const narrowed = {
        name,
        objects: [
          ...objects.filter((o) => !isTaskType(o)),
          ...task.resourceID(testTasks),
        ],
        actions,
      };
      const writes = actions.filter((a) => a !== "retrieve");
      if (writes.length === 0) return [narrowed];
      const typeWrites = {
        name: uniqueName("policy"),
        objects: [task.TYPE_RESOURCE_ID],
        actions: writes,
      };
      return [narrowed, typeWrites];
    }),
  );
};

interface RenderToolbarOptions {
  as?: Client | BuiltinRole;
  analytics?: Analytics.Sink;
  onStatuses?: CaptureStatusesProps["onStatuses"];
  /** Renders the layout beside the toolbar, as a drop target. */
  layout?: boolean;
}

// A client keeps its list answer after the list unmounts and serves it without a fetch,
// so each render takes a new client.
const renderToolbar = async ({
  as,
  analytics = Analytics.NOOP,
  onStatuses,
  layout = false,
}: RenderToolbarOptions = {}) => {
  if (typeof as !== "object") as = await createTestTasksClient(as ?? "Owner");
  onTestFinished(async () => await as.close());
  await as.connect();
  const { wrapper, store } = await createConsoleWrapper({ client: as });
  const created = await createSelectedPanel(store, client);
  // The panel's create broadcast may not have reached `as`, and opening a tab reads it.
  onTestFinished(as.panels.watch(created.panelKey).onChange(() => {}));
  await as.panels.retrieve(created.panelKey);
  // The Arc menu copies through the tree items, which the app provides at its root.
  const withStatus = (current?: connection.Status) => (
    <Synnax.TestProvider client={as} status={current}>
      <Analytics.Provider sink={analytics}>
        <Tree.Provider items={{}}>
          <Task.RegistryProvider registry={Task.REGISTRY}>
            <HaulProvider>
              {Task.TOOLBAR.content}
              {layout && <ProbeMosaic types={["task", "arc"]} tabs={Task.TABS} />}
            </HaulProvider>
            <Modals.Stack />
            {onStatuses != null && <CaptureStatuses onStatuses={onStatuses} />}
          </Task.RegistryProvider>
        </Tree.Provider>
      </Analytics.Provider>
    </Synnax.TestProvider>
  );
  // The layout suspends while it loads the selected panel, so the act that renders it
  // must be awaited.
  const { rerender } = await act(async () => render(withStatus(), { wrapper }));
  const setStatus = (next: connection.Status) => rerender(withStatus(next));
  return { created, store, setStatus };
};

const awaitTab = async (created: CreatedPanel, type: string): Promise<void> =>
  await waitFor(async () => {
    const doc = await client.panels.retrieve(created.panelKey);
    assert(doc.root.variant === "leaf", "panel root is not a leaf");
    const tab = doc.root.tabs.find(
      (t): t is panel.ViewTab => t.variant === "view" && t.type === type,
    );
    assertDefined(tab, `no ${type} tab was opened`);
  });

// The task's status streams in after the list fetch, so wait for the item it gates.
const openContextMenuUntil = async (name: string, text: string): Promise<void> => {
  await openContextMenu(name);
  await screen.findByText(text);
};

// A click can land before the list knows the row, so it repeats until the row
// reads as selected. Control adds the row to the selection.
const selectRow = async (name: string, control: boolean): Promise<void> => {
  await screen.findByText(name);
  await waitFor(() => {
    const row = screen.getByText(name).closest(".lyra-list__item");
    assertDefined(row, `no list item for ${name}`);
    if (row.getAttribute("aria-selected") !== "true") {
      if (control) fireEvent.keyDown(document.body, { key: "Control", ctrlKey: true });
      fireEvent.click(screen.getByText(name), { ctrlKey: control });
      if (control) fireEvent.keyUp(document.body, { key: "Control" });
    }
    expect(row.getAttribute("aria-selected")).toBe("true");
  });
};

const selectRows = async (first: string, ...others: string[]): Promise<void> => {
  await selectRow(first, false);
  for (const name of others) await selectRow(name, true);
};

// A client that can delete the tasks of the test, but not Arcs or channels. The Core
// updates the rack and deletes the status of each task that it deletes.
const createTaskDeleter = async (): Promise<Client> =>
  await createTestClientWithPolicy(client, [
    {
      name: uniqueName("retrieve"),
      objects: [
        ...task.resourceID(testTasks),
        arc.TYPE_RESOURCE_ID,
        arc.folder.TYPE_RESOURCE_ID,
        rack.TYPE_RESOURCE_ID,
        Device.SCOPE_RESOURCE_ID,
        channel.TYPE_RESOURCE_ID,
        ranger.TYPE_RESOURCE_ID,
        panel.TYPE_RESOURCE_ID,
        project.TYPE_RESOURCE_ID,
        user.TYPE_RESOURCE_ID,
        access.role.TYPE_RESOURCE_ID,
        access.policy.TYPE_RESOURCE_ID,
      ],
      actions: ["retrieve"],
    },
    {
      name: uniqueName("delete"),
      objects: [task.TYPE_RESOURCE_ID, status.TYPE_RESOURCE_ID],
      actions: ["delete"],
    },
    {
      name: uniqueName("update"),
      objects: [rack.TYPE_RESOURCE_ID],
      actions: ["update"],
    },
  ]);

const createArc = async (): Promise<arc.Arc> => {
  const a = await client.arcs.create({
    name: uniqueName("arc"),
    type: "automation",
    source: { mode: "text" },
  });
  createdArcs.push(a.key);
  return a;
};

// Binding an Arc to a rack gives it a task.
const createBoundArc = async (): Promise<{ arc: arc.Arc; task: task.Task }> => {
  const a = await createArc();
  const rack = await client.racks.create({ name: uniqueName("rack") });
  createdRacks.push(rack.key);
  const t = await client.arcs.updateTask(a.key, { rack: rack.key });
  assertDefined(t, "binding the Arc to a rack made no task");
  testTasks.push(t.key);
  return { arc: a, task: t };
};

// Returns the key of the first Arc tab in the panel.
const awaitArcTab = async ({ client, panelKey }: CreatedPanel): Promise<arc.Key> =>
  await waitFor(() => {
    const doc = client.panels.watch(panelKey).getCached();
    if (!query.isLive(doc) || doc.root.variant !== "leaf")
      throw new Error("panel doc not found");
    const match = doc.root.tabs.find(
      (t) => t.variant === "resource" && t.resource.type === "arc",
    );
    if (match?.variant !== "resource") throw new Error("Arc tab not found");
    return match.resource.key;
  });

const tabCount = async ({ client, panelKey }: CreatedPanel): Promise<number> => {
  const doc = await client.panels.retrieve(panelKey);
  if (doc.root.variant !== "leaf") throw new Error("expected a leaf panel root");
  return doc.root.tabs.length;
};

describe("task/Toolbar Arc rows", () => {
  it("shows an Arc that has a task with the Arc icon and its type", async () => {
    const { arc: a } = await createBoundArc();
    await renderToolbar();
    const row = (await screen.findByText(a.name)).closest(".lyra-list__item");
    assertDefined(row, `no list item for ${a.name}`);
    expect(row.querySelector(".lyra-icon--arc")).not.toBeNull();
    expect(row.textContent).toContain("Arc automation task");
    expect(row.textContent).not.toContain("Stopped");
  });

  describe("active scopes", () => {
    const setScopes = async (
      t: task.Task,
      paths: string[][],
      variant: status.Variant = "success",
    ) => {
      runningTasks.add(t.key);
      await client.statuses.set(
        createTaskStatus({
          variant,
          owner: task.resourceID(t.key),
          details: {
            running: true,
            configHash: t.configHash,
            rack: t.rack,
            data: { scopes: paths.map((path) => ({ path })) },
          },
        }),
      );
    };

    it("shows the stage path of each running scope", async () => {
      const { arc: a, task: t } = await createBoundArc();
      await renderToolbar();
      await screen.findByText(a.name);
      await setScopes(t, [
        ["main", "high_vac"],
        ["abort", "safed"],
      ]);
      expect(await screen.findByText("main › high_vac, abort › safed")).toBeTruthy();
    });

    it("keeps the stage path while a warning shows", async () => {
      const { arc: a, task: t } = await createBoundArc();
      await renderToolbar();
      await screen.findByText(a.name);
      await setScopes(t, [["main", "hold"]], "warning");
      expect(await screen.findByText("main › hold")).toBeTruthy();
    });

    it("hides the stage path while the Core is unreachable", async () => {
      const { arc: a, task: t } = await createBoundArc();
      const { setStatus } = await renderToolbar();
      await screen.findByText(a.name);
      await setScopes(t, [["main", "hold"]]);
      await screen.findByText("main › hold");
      setStatus(UNREACHABLE_STATUS);
      expect(screen.queryByText("main › hold")).toBeNull();
      expect(screen.getByText("Arc automation task")).toBeTruthy();
    });

    it("shows Idle when no scope runs", async () => {
      const { arc: a, task: t } = await createBoundArc();
      await renderToolbar();
      await screen.findByText(a.name);
      await setScopes(t, []);
      await waitFor(() => {
        const row = document.getElementById(t.key);
        if (row == null) throw new Error(`no list item for ${a.name}`);
        expect(within(row).getByText("Idle")).toBeTruthy();
      });
    });
  });

  it("grays the dot of a running task while the Core is unreachable", async () => {
    const t = await createTask({ running: true });
    const { setStatus } = await renderToolbar();
    await screen.findByText(t.name);
    const dotColor = () => {
      const row = document.getElementById(t.key);
      assertDefined(row, `no list item for ${t.name}`);
      return getBySelector<SVGElement>(row, ".console-task__status-indicator").style
        .color;
    };
    await waitFor(() => expect(dotColor()).toBe(Status.VARIANT_COLORS.success));
    setStatus(UNREACHABLE_STATUS);
    expect(dotColor()).toBe(Status.VARIANT_COLORS.disabled);
  });

  it("keeps the loading button of a task while the Core is unreachable", async () => {
    const t = await createTask();
    await client.statuses.set(
      createTaskStatus({ owner: task.resourceID(t.key), variant: "loading" }),
    );
    const { setStatus } = await renderToolbar();
    await screen.findByText(t.name);
    // The dot of a loading task has a loading icon too.
    const loadingButtons = () => {
      const row = document.getElementById(t.key);
      assertDefined(row, `no list item for ${t.name}`);
      return row.querySelectorAll("button .lyra-icon--loading").length;
    };
    await waitFor(() => expect(loadingButtons()).toBe(1));
    setStatus(UNREACHABLE_STATUS);
    expect(loadingButtons()).toBe(1);
  });

  it("stops the data saving pulse while the Core is unreachable", async () => {
    const t = await createTask({
      config: { dataSavingDisabled: false },
      running: true,
    });
    const { setStatus } = await renderToolbar();
    await screen.findByText(t.name);
    const button = () => {
      const row = document.getElementById(t.key);
      assertDefined(row, `no list item for ${t.name}`);
      return getIconButton(row, "database");
    };
    const ACTIVE = "console-task__data-saving--active";
    await waitFor(() => expect(button().classList).toContain(ACTIVE));
    setStatus(UNREACHABLE_STATUS);
    expect(button().classList).not.toContain(ACTIVE);
  });

  it("leaves out an Arc that has no task", async () => {
    const unbound = await createArc();
    const { arc: bound } = await createBoundArc();
    await renderToolbar();
    await screen.findByText(bound.name);
    expect(screen.queryByText(unbound.name)).toBeNull();
  });

  it("opens the Arc editor on double click", async () => {
    const { arc: a } = await createBoundArc();
    const { created } = await renderToolbar();
    await screen.findByText(a.name);
    fireEvent.doubleClick(screen.getByText(a.name));
    expect(await awaitArcTab(created)).toBe(a.key);
  });

  it("opens an Arc dropped on the layout as its tab", async () => {
    const { arc: a } = await createBoundArc();
    const { created } = await renderToolbar({ layout: true });
    await screen.findByText(a.name);
    const leaf = await waitFor(() => getBySelector(document, ".pluto-mosaic__leaf"));
    await userEvent.dragAndDrop(screen.getByText(a.name), leaf);
    expect(await awaitArcTab(created)).toBe(a.key);
  });

  it("starts the Arc from its start button", async () => {
    const { arc: a, task: t } = await createBoundArc();
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      await renderToolbar();
      await screen.findByText(a.name);
      const start = await waitFor(() => {
        const row = document.getElementById(t.key);
        if (row == null) throw new Error(`no list item for ${a.name}`);
        return getIconButton(row, "play");
      });
      fireEvent.click(start);
      expect((await awaitCommand(streamer, t.key)).type).toBe("start");
    } finally {
      streamer.close();
    }
  });

  it("keeps the editor closed when the start button is double clicked", async () => {
    const { arc: started, task: t } = await createBoundArc();
    const { arc: opened } = await createBoundArc();
    const { created } = await renderToolbar();
    await screen.findByText(started.name);
    await screen.findByText(opened.name);
    // The start button mounts only once the update permission resolves, so poll the
    // row for it instead of reading it off the first render.
    const start = await waitFor(() => {
      const row = document.getElementById(t.key);
      if (row == null) throw new Error(`no list item for ${started.name}`);
      return getIconButton(row, "play");
    });
    fireEvent.doubleClick(start);
    // Opening the other Arc gives a leaked double click time to land, so the tab count
    // below is not read before the editor would have appeared.
    fireEvent.doubleClick(screen.getByText(opened.name));
    expect(await awaitArcTab(created)).toBe(opened.key);
    expect(await tabCount(created)).toBe(1);
  });

  describe("context menu", () => {
    it("opens the Arc editor from Edit", async () => {
      const { arc: a } = await createBoundArc();
      const { created } = await renderToolbar();
      await openContextMenuUntil(a.name, "Edit");
      fireEvent.click(screen.getByText("Edit"));
      expect(await awaitArcTab(created)).toBe(a.key);
    });

    it("renames the Arc through the inline editor", async () => {
      const { arc: a } = await createBoundArc();
      await renderToolbar();
      await openContextMenuUntil(a.name, "Rename");
      fireEvent.click(screen.getByText("Rename"));
      const editor = await awaitTextEditing(`text-${a.key}`);
      const renamed = uniqueName("renamed");
      commitTextEdit(editor, renamed);
      await waitFor(async () =>
        expect((await client.arcs.retrieve({ key: a.key })).name).toBe(renamed),
      );
    });

    it("deletes the Arc after confirmation", async () => {
      const { arc: a } = await createBoundArc();
      await renderToolbar();
      await openContextMenuUntil(a.name, "Delete");
      fireEvent.click(screen.getByText("Delete"));
      await screen.findByText(`Are you sure you want to delete ${a.name}?`);
      fireEvent.click(findButton("Delete"));
      await waitFor(async () => {
        await expect(client.arcs.retrieve({ key: a.key })).rejects.toSatisfy((e) =>
          NotFoundError.matches(e),
        );
      });
    });
  });

  describe("selection with a task", () => {
    it("starts the Arc and the task, reporting each", async () => {
      const { arc: a } = await createBoundArc();
      const t = await createTask({ running: false });
      const analytics = createTestSink();
      await renderToolbar({ analytics });
      await selectRows(t.name, a.name);
      await openContextMenuUntil(a.name, "Start");
      fireEvent.click(screen.getByText("Start"));
      await waitFor(() => {
        expect(analytics.capture).toHaveBeenCalledWith("task_started", {
          type: NI.Task.ANALOG_READ_TYPE,
        });
        expect(analytics.capture).toHaveBeenCalledWith("automation_deployed", {});
      });
    });

    it("deletes the Arc and the task after one confirmation", async () => {
      const { arc: a } = await createBoundArc();
      const t = await createTask();
      await renderToolbar();
      await selectRows(t.name, a.name);
      await openContextMenuUntil(a.name, "Delete");
      fireEvent.click(screen.getByText("Delete"));
      await screen.findByRole("dialog");
      fireEvent.click(findButton("Delete"));
      await waitFor(async () => {
        await expect(client.arcs.retrieve({ key: a.key })).rejects.toSatisfy((e) =>
          NotFoundError.matches(e),
        );
        await expect(client.tasks.retrieve(t.key)).rejects.toSatisfy((e) =>
          NotFoundError.matches(e),
        );
      });
    });

    it("hides Delete when the Arc cannot be deleted", async () => {
      const { arc: a } = await createBoundArc();
      const t = await createTask();
      await renderToolbar({ as: await createTaskDeleter() });
      // The client sees Delete on the task alone, so its grants have loaded.
      await openContextMenuUntil(t.name, "Delete");
      fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      await waitFor(() =>
        expect(document.querySelector(".lyra-menu-context")).toBeNull(),
      );
      await selectRows(t.name, a.name);
      await openContextMenuUntil(a.name, "Reload Console");
      expect(screen.queryByText("Delete")).toBeNull();
    });
  });
});

describe("task/Toolbar", () => {
  it("renders a created task with its parsed type", async () => {
    const t = await createTask();
    await renderToolbar();
    expect(await screen.findByText(t.name)).toBeTruthy();
    expect((await screen.findAllByText("NI analog read task")).length).toBeGreaterThan(
      0,
    );
  });

  it("withholds the empty message until the task list answers", async () => {
    const t = await createTask();
    await renderToolbar();
    expect(screen.queryByText("No tasks")).toBeNull();
    await screen.findByText(t.name);
  });

  it("opens the task selector tab from the create action", async () => {
    const { created } = await renderToolbar();
    await waitFor(() => getIconButton(document.body, "add"));
    fireEvent.click(getIconButton(document.body, "add"));
    await awaitTab(created, "taskSelector");
  });

  it("opens the task's resource tab on double click", async () => {
    const t = await createTask();
    const { created } = await renderToolbar();
    await screen.findByText(t.name);
    // Re-query synchronously: async status/permission resolutions can replace the
    // text node, detaching a match held across an await before the event lands.
    fireEvent.doubleClick(screen.getByText(t.name));
    expect(await awaitTaskResourceTab(created)).toBe(t.key);
  });

  it("opens a task dropped on the layout as its tab", async () => {
    const t = await createTask();
    const { created } = await renderToolbar({ layout: true });
    await screen.findByText(t.name);
    const leaf = await waitFor(() => getBySelector(document, ".pluto-mosaic__leaf"));
    await userEvent.dragAndDrop(screen.getByText(t.name), leaf);
    expect(await awaitTaskResourceTab(created)).toBe(t.key);
  });

  it("refuses to open a task of another project dropped on the layout", async () => {
    const owner = await createPanelProject(client);
    const t = await createTask({ project: owner });
    const onStatuses = vi.fn<CaptureStatusesProps["onStatuses"]>();
    const { created, store } = await renderToolbar({ layout: true, onStatuses });
    await screen.findByText(t.name);
    const leaf = await waitFor(() => getBySelector(document, ".pluto-mosaic__leaf"));
    await userEvent.dragAndDrop(screen.getByText(t.name), leaf);
    await waitFor(() => expect(onStatuses.mock.lastCall?.[0]).toHaveLength(1));
    expect(onStatuses.mock.lastCall?.[0][0]).toMatchObject({
      message: "Failed to open tab",
      description:
        "What you dropped belongs to another project. Open it from its toolbar to " +
        "switch to that project.",
    });
    expect(await tabCount(created)).toBe(0);
    expect(Session.Panel.selectSelectedTabs(store.getState())).toEqual([]);
    expect(Session.Project.selectSelected(store.getState())).toBe(created.project);
  });

  describe("start of a task that was never deployed", () => {
    const clickStart = async (name: string): Promise<void> => {
      const button = await screen.findByRole("button", { name: `Start ${name}` });
      fireEvent.click(button);
    };

    const clickMenuStart = async (name: string): Promise<void> => {
      await openContextMenuUntil(name, "Start");
      fireEvent.click(screen.getByText("Start"));
    };

    // Renders the toolbar, starts the task, and returns the first command it gets. A
    // start that sends no command shows as the stop that follows the failure.
    const startAndRead = async (
      t: Pick<task.Task, "key" | "name">,
      start: (name: string) => Promise<void>,
      failure?: string,
    ): Promise<{ cmd: task.Command; statuses: Status.NotificationSpec[] }> => {
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      let statuses: Status.NotificationSpec[] = [];
      await renderToolbar({ onStatuses: (next) => (statuses = next) });
      await start(t.name);
      if (failure != null) {
        await waitFor(() =>
          expect(statuses).toContainEqual(
            expect.objectContaining({
              name: t.name,
              message: "Failed to start task",
              description: expect.stringContaining(failure),
            }),
          ),
        );
        await client.tasks.executeCommand({ task: t.key, type: "stop" });
      }
      return { cmd: await awaitCommand(streamer, t.key), statuses };
    };

    it.each([
      { from: "button", start: clickStart },
      { from: "context menu", start: clickMenuStart },
    ])("deploys the task from its $from", async ({ start }) => {
      const t = await createDigitalWrite(0, 1);
      const { cmd } = await startAndRead(t, start);
      expect(cmd).toMatchObject({ type: "start", pinned: true });
      const deployed = await client.tasks.retrieve({
        key: t.key,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(cmd.configHash).toBe(deployed.configHash);
      const keys = deployed.config.channels.flatMap((c) => [
        c.cmdChannel,
        c.stateChannel,
      ]);
      expect(keys).not.toContain(0);
      expect(await client.channels.retrieve(keys)).toHaveLength(4);
    });

    it.each([
      { from: "button", start: clickStart },
      { from: "context menu", start: clickMenuStart },
    ])("says that no device is selected from its $from", async ({ start }) => {
      const t = await createLabJackRead();
      const { cmd, statuses } = await startAndRead(t, start, "Device is required");
      expect(cmd.type).toBe("stop");
      expect(statuses[0].description).toContain("Open the task");
    });

    it("sends a plain start for a user who cannot edit the task", async () => {
      const t = await createDigitalWrite(0);
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      await renderToolbar({ as: "Operator" });
      await clickStart(t.name);
      const cmd = await awaitCommand(streamer, t.key);
      expect(cmd.type).toBe("start");
      expect(cmd.pinned).not.toBe(true);
      expect((await client.tasks.retrieve(t.key)).configHash).toBe(t.configHash);
    });

    it("deploys in the project that is open", async () => {
      const t = await createDigitalWrite(0);
      const form = await NI.Task.FORMS[NI.Task.DIGITAL_WRITE_TYPE].load();
      const deploy = vi.spyOn(form, "deploy");
      onTestFinished(() => deploy.mockRestore());
      const { store } = await renderToolbar();
      const openProject = await act(async () => await selectTestProject(store, client));
      await clickStart(t.name);
      await waitFor(() =>
        expect(deploy).toHaveBeenCalledExactlyOnceWith(
          expect.objectContaining({ key: t.key, openProject }),
        ),
      );
      expect(await deploy.mock.results[0].value).toBe(true);
    });

    it("runs the checks of the form against the device", async () => {
      const t = await createDigitalWrite(3, 3);
      const { cmd } = await startAndRead(t, clickStart, "Open the task");
      expect(cmd.type).toBe("stop");
      const { config } = await client.tasks.retrieve({
        key: t.key,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(config.channels.map((c) => [c.cmdChannel, c.stateChannel])).toEqual([
        [0, 0],
        [0, 0],
      ]);
    });
  });

  describe("data saving button", () => {
    const getRow = (name: string): HTMLElement => {
      const row = screen.getByText(name).closest<HTMLElement>(".lyra-list__item");
      assertDefined(row, `no list item for ${name}`);
      return row;
    };

    it("disables data saving for a task whose config has it enabled", async () => {
      const t = await createTask({ config: { dataSavingDisabled: false } });
      await renderToolbar();
      await screen.findByText(t.name);
      fireEvent.click(
        await within(getRow(t.name)).findByRole("button", {
          name: "Data saving enabled. Click to disable.",
        }),
      );
      await waitFor(async () => {
        const updated = await client.tasks.retrieve(t.key);
        expect(updated.config).toMatchObject({ dataSavingDisabled: true });
      });
    });

    it("enables data saving for a task whose config has it disabled", async () => {
      const t = await createTask({ config: { dataSavingDisabled: true } });
      await renderToolbar();
      await screen.findByText(t.name);
      fireEvent.click(
        await within(getRow(t.name)).findByRole("button", {
          name: "Data saving disabled. Click to enable.",
        }),
      );
      await waitFor(async () => {
        const updated = await client.tasks.retrieve(t.key);
        expect(updated.config).toMatchObject({ dataSavingDisabled: false });
      });
    });

    it("hides the button for a task without the config field", async () => {
      const t = await createTask({ type: "pagerduty_alert" });
      await renderToolbar();
      await screen.findByText(t.name);
      expect(
        within(getRow(t.name)).queryByRole("button", { name: /^Data saving/ }),
      ).toBeNull();
    });

    it("leaves the config unchanged when a viewer clicks the button", async () => {
      const t = await createTask({ config: { dataSavingDisabled: false } });
      await renderToolbar({ as: "Viewer" });
      await screen.findByText(t.name);
      fireEvent.click(
        await within(getRow(t.name)).findByRole("button", {
          name: "Data saving enabled",
        }),
      );
      const updated = await client.tasks.retrieve(t.key);
      expect(updated.config).toMatchObject({ dataSavingDisabled: false });
    });
  });

  describe("context menu", () => {
    it("opens the resource tab from Edit configuration", async () => {
      const t = await createTask();
      const { created } = await renderToolbar();
      await openContextMenu(t.name);
      fireEvent.click(await screen.findByText("Edit configuration"));
      expect(await awaitTaskResourceTab(created)).toBe(t.key);
    });

    it("offers Reload Console", async () => {
      const t = await createTask();
      await renderToolbar();
      await openContextMenu(t.name);
      expect(await screen.findByText("Reload Console")).toBeTruthy();
    });

    it("issues a start command for a stopped task", async () => {
      const t = await createTask({ running: false });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        await renderToolbar();
        await openContextMenuUntil(t.name, "Start");
        fireEvent.click(screen.getByText("Start"));
        const cmd = await awaitCommand(streamer, t.key);
        expect(cmd.type).toBe("start");
      } finally {
        streamer.close();
      }
    });

    it("reports the type of a task it started", async () => {
      const t = await createTask({ running: false });
      const analytics = createTestSink();
      await renderToolbar({ analytics });
      await openContextMenuUntil(t.name, "Start");
      fireEvent.click(screen.getByText("Start"));
      await waitFor(() =>
        expect(analytics.capture).toHaveBeenCalledWith("task_started", {
          type: NI.Task.ANALOG_READ_TYPE,
        }),
      );
    });

    it("issues a stop command for a running task", async () => {
      const t = await createTask({ running: true });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        await renderToolbar();
        await openContextMenuUntil(t.name, "Stop");
        fireEvent.click(screen.getByText("Stop"));
        const cmd = await awaitCommand(streamer, t.key);
        expect(cmd.type).toBe("stop");
      } finally {
        streamer.close();
      }
    });

    it("updates an open menu when the task starts running", async () => {
      const t = await createTask({ running: false });
      await renderToolbar();
      await openContextMenuUntil(t.name, "Start");
      await setRunning(t, true);
      expect(await screen.findByText("Stop")).toBeTruthy();
      expect(screen.queryByText("Start")).toBeNull();
    });

    it("redeploys a drifted running task from the context menu", async () => {
      const t = await createDigitalWrite(0);
      await setRunning(t, true, true);
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        await renderToolbar();
        await openContextMenuUntil(t.name, "Redeploy");
        fireEvent.click(screen.getByText("Redeploy"));
        const cmd = await awaitCommand(streamer, t.key);
        expect(cmd.type).toBe("start");
      } finally {
        streamer.close();
      }
    });

    it("asks once for all the tasks whose deploys stop automations", async () => {
      const created = [await createStoppingRead(), await createStoppingRead()];
      const tasks = created.map(({ read }) => read);
      const streamers = await Promise.all(
        tasks.map(async () => await client.openStreamer(task.COMMAND_CHANNEL_NAME)),
      );
      onTestFinished(() => streamers.forEach((s) => s.close()));
      await renderToolbar();
      await selectRows(tasks[0].name, tasks[1].name);
      await openContextMenuUntil(tasks[1].name, "Start");
      fireEvent.click(screen.getByText("Start"));
      const dialog = within(await screen.findByRole("dialog"));
      for (const { arc } of created) expect(dialog.getByText(arc.name)).toBeTruthy();
      fireEvent.click(dialog.getByRole("button", { name: /^Deploy/ }));
      const commands = await Promise.all(
        tasks.map(async (t, i) => await awaitCommand(streamers[i], t.key)),
      );
      expect(commands.map(({ type }) => type)).toEqual(["start", "start"]);
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("does not ask again about a task that waits for the answer", async () => {
      const { read } = await createStoppingRead();
      const as = await createTestTasksClient("Owner");
      const retrieve = vi.spyOn(as.arcs, "retrieveAffectedPrograms");
      await renderToolbar({ as });
      await openContextMenuUntil(read.name, "Start");
      fireEvent.click(screen.getByText("Start"));
      await screen.findByRole("dialog");
      await openContextMenuUntil(read.name, "Start");
      fireEvent.click(screen.getByText("Start"));
      fireEvent.click(screen.getByRole("button", { name: /^Cancel/ }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(retrieve).toHaveBeenCalledOnce();
    });

    it("starts only the stopped tasks of a selection", async () => {
      const running = await createDigitalWrite(0);
      const stopped = await createDigitalWrite(0);
      const other = await createDigitalWrite(0);
      await setRunning(running, true, true);
      await setRunning(stopped, false);
      const openStreamer = async () => {
        const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => streamer.close());
        return streamer;
      };
      const [streamer, runningStreamer] = [await openStreamer(), await openStreamer()];
      await renderToolbar();
      await selectRows(running.name, stopped.name);
      await openContextMenuUntil(stopped.name, "Start");
      expect(screen.getByText("Redeploy")).toBeTruthy();
      fireEvent.click(screen.getByText("Start"));
      await awaitCommand(streamer, stopped.key, "start");
      // A later deploy of another task gives a wrong start the time to go out.
      fireEvent.click(screen.getByRole("button", { name: `Start ${other.name}` }));
      await awaitCommand(streamer, other.key, "start");
      await client.tasks.executeCommand({ task: running.key, type: "stop" });
      expect((await awaitCommand(runningStreamer, running.key)).type).toBe("stop");
    });

    it("says that a task still runs when its redeploy fails", async () => {
      const t = await createLabJackRead();
      await setRunning(t, true, true);
      let statuses: Status.NotificationSpec[] = [];
      await renderToolbar({ onStatuses: (next) => (statuses = next) });
      await openContextMenuUntil(t.name, "Redeploy");
      fireEvent.click(screen.getByText("Redeploy"));
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            name: t.name,
            message: "Failed to deploy changes",
            description:
              "The task still runs its last deployed config. Open the task to check " +
              "its configuration, then redeploy it. Device is required",
          }),
        ),
      );
    });

    it("cancels a redeploy that is under way on a stop", async () => {
      const t = await createDigitalWrite(0);
      const other = await createDigitalWrite(0);
      await setRunning(t, true, true);
      const openStreamer = async () => {
        const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => streamer.close());
        return streamer;
      };
      const [streamer, otherStreamer] = [await openStreamer(), await openStreamer()];
      await renderToolbar();
      const stop = await screen.findByRole("button", { name: `Stop ${t.name}` });
      await openContextMenuUntil(t.name, "Redeploy");
      fireEvent.click(screen.getByText("Redeploy"));
      fireEvent.click(stop);
      expect((await awaitCommand(streamer, t.key)).type).toBe("stop");
      // A later deploy of another task gives the redeploy the time to send its start.
      fireEvent.click(screen.getByRole("button", { name: `Start ${other.name}` }));
      await awaitCommand(otherStreamer, other.key, "start");
      await client.tasks.executeCommand({ task: t.key, type: "stop" });
      expect((await awaitCommand(streamer, t.key)).type).toBe("stop");
    });

    it("hides Redeploy when the running instance matches the stored config", async () => {
      const t = await createTask({ running: true });
      await renderToolbar();
      await openContextMenuUntil(t.name, "Stop");
      expect(screen.queryByText("Redeploy")).toBeNull();
    });

    it("enables data saving for a task whose config has it disabled", async () => {
      const t = await createTask({ config: { dataSavingDisabled: true } });
      await renderToolbar();
      await openContextMenuUntil(t.name, "Enable data saving");
      fireEvent.click(screen.getByText("Enable data saving"));
      await waitFor(async () => {
        const updated = await client.tasks.retrieve(t.key);
        expect(updated.config).toMatchObject({ dataSavingDisabled: false });
      });
    });

    it("disables data saving for a task whose config has it enabled", async () => {
      const t = await createTask({ config: { dataSavingDisabled: false } });
      await renderToolbar();
      await openContextMenuUntil(t.name, "Disable data saving");
      fireEvent.click(screen.getByText("Disable data saving"));
      await waitFor(async () => {
        const updated = await client.tasks.retrieve(t.key);
        expect(updated.config).toMatchObject({ dataSavingDisabled: true });
      });
    });

    const retrieveInputType = async (key: task.Key): Promise<DataType> => {
      const { config } = await createTestClient().tasks.retrieve({ key });
      const { channels } = config as { channels: { channel: channel.Key }[] };
      return (await client.channels.retrieve(channels[0].channel)).dataType;
    };

    it("saves the setting, then asks once before restarts that stop automations", async () => {
      const created = [await createStoppingRead(), await createStoppingRead()];
      const tasks = created.map(({ read }) => read);
      for (const t of tasks) await setRunning(t, true);
      await renderToolbar();
      await selectRows(tasks[0].name, tasks[1].name);
      await openContextMenuUntil(tasks[1].name, "Disable data saving");
      fireEvent.click(screen.getByText("Disable data saving"));
      const dialog = within(await screen.findByRole("dialog"));
      for (const { arc } of created) expect(dialog.getByText(arc.name)).toBeTruthy();
      for (const { key } of tasks) {
        const { config } = await createTestClient().tasks.retrieve({ key });
        expect(config).toMatchObject({ dataSavingDisabled: true });
      }
      const streamers = await Promise.all(
        tasks.map(async () => await client.openStreamer(task.COMMAND_CHANNEL_NAME)),
      );
      onTestFinished(() => streamers.forEach((s) => s.close()));
      fireEvent.click(dialog.getByRole("button", { name: /^Deploy/ }));
      const commands = await Promise.all(
        tasks.map(async (t, i) => await awaitCommand(streamers[i], t.key)),
      );
      expect(commands.map(({ type }) => type)).toEqual(["start", "start"]);
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("corrects the unit of a channel when the answer says so", async () => {
      const ch = await client.channels.create({
        name: uniqueName("inlet"),
        dataType: DataType.FLOAT64,
        virtual: true,
        unit: "psi",
      });
      const { key: device } = await createLabJackDevice(client);
      const read = await client.tasks.create({
        name: uniqueName("task"),
        type: LabJack.Task.READ_TYPE,
        config: LabJack.Task.READ_SCHEMAS.config.parse({
          device,
          channels: [createAnalogReadChannel("AIN0", { channel: ch.key })],
        }),
      });
      createdTasks.push(read.key);
      testTasks.push(read.key);
      await setRunning(read, true);
      await renderToolbar();
      await openContextMenuUntil(read.name, "Disable data saving");
      fireEvent.click(screen.getByText("Disable data saving"));
      const dialog = within(await screen.findByRole("dialog"));
      fireEvent.click(dialog.getByText("It was always V"));
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      fireEvent.click(dialog.getByRole("button", { name: /^Deploy/ }));
      await awaitCommand(streamer, read.key);
      const { units } = await createTestClient().channels.retrieve(ch.key);
      expect(Object.values(units ?? {})).toEqual(["V"]);
    });

    it("leaves a task on its old config when the question is cancelled", async () => {
      const { read } = await createStoppingRead();
      await setRunning(read, true);
      const { key } = read;
      await renderToolbar();
      await openContextMenuUntil(read.name, "Disable data saving");
      fireEvent.click(screen.getByText("Disable data saving"));
      await screen.findByRole("dialog");
      fireEvent.click(screen.getByRole("button", { name: /^Cancel/ }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect((await retrieveInputType(key)).toString()).toBe("int16");
    });

    it("leaves a task alone that stops while the question is open", async () => {
      const { read: stopped } = await createStoppingRead();
      const { read: running } = await createStoppingRead();
      for (const t of [stopped, running]) await setRunning(t, true);
      await renderToolbar();
      await selectRows(stopped.name, running.name);
      await openContextMenuUntil(running.name, "Disable data saving");
      fireEvent.click(screen.getByText("Disable data saving"));
      const dialog = within(await screen.findByRole("dialog"));
      await setRunning(stopped, false);
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      fireEvent.click(dialog.getByRole("button", { name: /^Deploy/ }));
      await awaitCommand(streamer, running.key, "start");
      expect((await retrieveInputType(stopped.key)).toString()).toBe("int16");
    });

    it("hides the data saving items for a task without the config field", async () => {
      const t = await createTask({ type: "pagerduty_alert" });
      await renderToolbar();
      await openContextMenu(t.name);
      await screen.findByText("Edit configuration");
      expect(screen.queryByText("Enable data saving")).toBeNull();
      expect(screen.queryByText("Disable data saving")).toBeNull();
    });

    it("renames a stopped task through the inline editor", async () => {
      const t = await createTask();
      await renderToolbar();
      await openContextMenu(t.name);
      fireEvent.click(await screen.findByText("Rename"));
      const editor = await awaitTextEditing(`text-${t.key}`);
      const renamed = uniqueName("renamed");
      commitTextEdit(editor, renamed);
      await waitFor(async () =>
        expect((await client.tasks.retrieve(t.key)).name).toBe(renamed),
      );
    });

    it("renames a running task without asking for confirmation", async () => {
      const t = await createTask({ running: true });
      await renderToolbar();
      await openContextMenuUntil(t.name, "Stop");
      fireEvent.click(screen.getByText("Rename"));
      const editor = await awaitTextEditing(`text-${t.key}`);
      const renamed = uniqueName("renamed");
      commitTextEdit(editor, renamed);
      await waitFor(async () =>
        expect((await client.tasks.retrieve(t.key)).name).toBe(renamed),
      );
      expect(screen.queryByText(/Are you sure you want to rename/)).toBeNull();
    });

    it("deletes a task after confirmation", async () => {
      const t = await createTask();
      await renderToolbar();
      await openContextMenuUntil(t.name, "Delete");
      fireEvent.click(screen.getByText("Delete"));
      await screen.findByText(`Are you sure you want to delete ${t.name}?`);
      fireEvent.click(findButton("Delete"));
      await waitFor(async () => {
        await expect(client.tasks.retrieve(t.key)).rejects.toSatisfy((e) =>
          NotFoundError.matches(e),
        );
      });
    });
  });

  describe("permission to command tasks", () => {
    const createStoppedTask = async () => await createTask({ running: false });

    it("withholds the start/stop button and its items from a viewer", async () => {
      const t = await createStoppedTask();
      await renderToolbar({ as: "Viewer" });
      await screen.findByText(t.name);
      expect(queryIconButton(document.body, "play")).toBeNull();
      await openContextMenu(t.name);
      expect(screen.queryByText("Start")).toBeNull();
      expect(screen.queryByText("Stop")).toBeNull();
    });

    it("withholds Edit configuration from an operator", async () => {
      const t = await createStoppedTask();
      await renderToolbar({ as: "Operator" });
      await screen.findByText(t.name);
      await openContextMenuUntil(t.name, "Start");
      expect(screen.queryByText("Edit configuration")).toBeNull();
    });

    it("offers the start/stop button and its items to an operator", async () => {
      const t = await createStoppedTask();
      await renderToolbar({ as: "Operator" });
      await screen.findByText(t.name);
      await waitFor(() =>
        expect(queryIconButton(document.body, "play")).not.toBeNull(),
      );
      await openContextMenu(t.name);
      expect(await screen.findByText("Start")).toBeTruthy();
    });
  });

  describe("plot", () => {
    const createValue = async () =>
      await client.channels.create({
        name: uniqueName("value"),
        dataType: "float32",
        virtual: true,
      });

    it("plots the enabled channels of a read task", async () => {
      const [shown, skipped] = await Promise.all([createValue(), createValue()]);
      const t = await createTask({
        config: {
          channels: [
            { ...NI.Task.createAIChannel(), channel: shown.key, disabled: false },
            { ...NI.Task.createAIChannel(), channel: skipped.key, disabled: true },
          ],
        },
      });
      const { store } = await renderToolbar();
      await openContextMenuUntil(t.name, "Plot");
      fireEvent.click(screen.getByText("Plot"));
      const tab = await resolveFocusedTab(
        store,
        client,
        (tab) => tab.variant === "resource" && tab.resource.type === "lineplot",
      );
      assert(tab.variant === "resource", "the plot did not open in a resource tab");
      const plot = await client.linePlots.retrieve(tab.resource.key);
      expect(plot.name).toBe(`Plot for ${t.name}`);
      expect(plot.channels.y1).toEqual([shown.key]);
    });

    it("reopens the plot of a set of tasks picked in another order", async () => {
      const [a, b] = await Promise.all([createValue(), createValue()]);
      const [first, second] = await Promise.all(
        [a, b].map(
          async ({ key }) =>
            await createTask({
              config: {
                channels: [
                  { ...NI.Task.createAIChannel(), channel: key, disabled: false },
                ],
              },
            }),
        ),
      );
      const { created: panel } = await renderToolbar();
      const plotRows = async (...names: string[]) => {
        await selectRows(names[0], ...names.slice(1));
        await openContextMenuUntil(names[0], "Plot");
        fireEvent.click(screen.getByText("Plot"));
      };
      const findPlots = async () =>
        await client.linePlots.retrieve({ projects: [panel.project] });
      await plotRows(first.name, second.name);
      const plot = await waitFor(async () => {
        const [created] = await findPlots();
        assertDefined(created, "the line plot was not created");
        return created;
      });
      await client.linePlots.dispatch(plot.key, [
        lineplot.removeChannel({ axisKey: "y1", channel: b.key }),
      ]);
      await plotRows(second.name, first.name);
      await waitFor(async () => {
        const plots = await findPlots();
        expect(plots.map(({ key }) => key)).toEqual([plot.key]);
        expect(plots[0].channels.y1).toEqual([a.key, b.key]);
      });
    });

    it("offers no Plot for a write task", async () => {
      const t = await createTask({ type: NI.Task.ANALOG_WRITE_TYPE });
      await renderToolbar();
      await openContextMenuUntil(t.name, "Edit configuration");
      expect(screen.queryByText("Plot")).toBeNull();
    });
  });
});

describe("task/Toolbar channels of a deleted EtherCAT task", () => {
  // Slaves stay on the Core, and a slave keeps its rack from deletion.
  let slaveRack: rack.Rack;
  beforeAll(async () => {
    slaveRack = await client.racks.create({ name: uniqueName("ecat_rack") });
  });

  const createChannels = async (count: number): Promise<channel.Channel[]> =>
    await client.channels.create(
      Array.from({ length: count }, () => ({
        name: uniqueName("ecat_channel"),
        dataType: "uint16",
      })),
    );

  const createSlave = async (): Promise<string> =>
    (await createBusSlave(client, await createMaster(client, slaveRack.key))).key;

  const createReadTask = async (channels: channel.Channel[]) => {
    const slave = await createSlave();
    return await createTask({
      type: EtherCAT.Task.READ_TYPE,
      config: EtherCAT.Task.READ_SCHEMAS.config.parse({
        channels: channels.map((c, i) => ({
          ...EtherCAT.Task.createEntryReadChannel(slave, {
            ...STATUS_ENTRY,
            subIndex: i + 1,
          }),
          channel: c.key,
        })),
      }),
    });
  };

  const createWriteTask = async (cmd: channel.Channel, state: channel.Channel) => {
    const slave = await createSlave();
    return await createTask({
      type: EtherCAT.Task.WRITE_TYPE,
      config: EtherCAT.Task.WRITE_SCHEMAS.config.parse({
        channels: [
          {
            ...EtherCAT.Task.createEntryWriteChannel(slave, STATUS_ENTRY),
            cmdChannel: cmd.key,
            stateChannel: state.key,
          },
        ],
      }),
    });
  };

  const retrieveKeys = async (channels: channel.Channel[]): Promise<channel.Key[]> =>
    (
      await client.channels.retrieve({
        where: { key: { in: channels.map(({ key }) => key) } },
      })
    )
      .map(({ key }) => key)
      .sort();

  const keysOf = (...channels: channel.Channel[]): channel.Key[] =>
    channels.map(({ key }) => key).sort();

  const openDelete = async (t: task.Task): Promise<void> => {
    await openContextMenuUntil(t.name, "Delete");
    fireEvent.click(screen.getByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${t.name}?`);
  };

  const deleteWithChannels = (label: string): void => {
    fireEvent.click(screen.getByRole("checkbox", { name: label }));
    fireEvent.click(findButton("Delete"));
  };

  const expectDeleted = async (t: task.Task): Promise<void> =>
    await waitFor(async () => {
      await expect(client.tasks.retrieve(t.key)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });

  it("deletes the channels of the task when the box is on", async () => {
    const channels = await createChannels(2);
    const t = await createReadTask(channels);
    await renderToolbar();
    await openDelete(t);
    deleteWithChannels("Also delete the 2 channels it created");
    await waitFor(async () => expect(await retrieveKeys(channels)).toEqual([]));
    await expectDeleted(t);
  });

  it("deletes only the task when the box is off", async () => {
    const channels = await createChannels(1);
    const t = await createReadTask(channels);
    await renderToolbar();
    await openDelete(t);
    const box = screen.getByRole("checkbox", {
      name: "Also delete the 1 channel it created",
    });
    expect(box).toHaveProperty("checked", false);
    fireEvent.click(findButton("Delete"));
    await expectDeleted(t);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await retrieveKeys(channels)).toEqual(keysOf(...channels));
  });

  it("shows no box for a task that owns no channels", async () => {
    const channels = await createChannels(1);
    const dev = await createNIDevice(client);
    const t = await createTask({
      config: {
        ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
        channels: [
          {
            ...NI.Task.createAIChannel("ai_voltage"),
            key: id.create(),
            device: dev.key,
            channel: channels[0].key,
          },
        ],
      },
    });
    await renderToolbar();
    await openDelete(t);
    expect(within(screen.getByRole("dialog")).queryByRole("checkbox")).toBeNull();
  });

  it("deletes the command and state channels of a write task", async () => {
    const [cmd, state] = await createChannels(2);
    const t = await createWriteTask(cmd, state);
    await renderToolbar();
    await openDelete(t);
    deleteWithChannels("Also delete the 2 channels it created");
    await waitFor(async () => expect(await retrieveKeys([cmd, state])).toEqual([]));
  });

  it("keeps a channel that another task uses and reports why", async () => {
    const [own, shared] = await createChannels(2);
    const t = await createReadTask([own, shared]);
    const other = await createReadTask([shared]);
    let statuses: Status.NotificationSpec[] = [];
    await renderToolbar({ onStatuses: (s) => (statuses = s) });
    await openDelete(t);
    deleteWithChannels("Also delete the 2 channels it created");
    await waitFor(() => {
      const kept = statuses.find(({ message }) => message === "Kept 1 channel");
      assertDefined(kept, "no status names the kept channels");
      expect(kept.description).toContain(`because task ${other.name} uses it`);
    });
    await waitFor(async () =>
      expect(await retrieveKeys([own, shared])).toEqual(keysOf(shared)),
    );
  });

  it("offers no channel that a task of another type names", async () => {
    const ethercat = await createChannels(1);
    const t = await createReadTask(ethercat);
    const unowned = await createChannels(1);
    const dev = await createNIDevice(client);
    const o = await createTask({
      config: {
        ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
        channels: [
          {
            ...NI.Task.createAIChannel("ai_voltage"),
            key: id.create(),
            device: dev.key,
            channel: unowned[0].key,
          },
        ],
      },
    });
    await renderToolbar();
    await selectRows(t.name, o.name);
    await openContextMenuUntil(o.name, "Delete");
    fireEvent.click(screen.getByText("Delete"));
    await screen.findByText("Are you sure you want to delete 2 tasks?");
    deleteWithChannels("Also delete the 1 channel they created");
    await waitFor(async () => expect(await retrieveKeys(ethercat)).toEqual([]));
    expect(await retrieveKeys(unowned)).toEqual(keysOf(...unowned));
  });

  it("offers no box to a user who cannot delete channels", async () => {
    const channels = await createChannels(1);
    const t = await createReadTask(channels);
    await renderToolbar({ as: await createTaskDeleter() });
    await openDelete(t);
    expect(within(screen.getByRole("dialog")).queryByRole("checkbox")).toBeNull();
    fireEvent.click(findButton("Delete"));
    await expectDeleted(t);
    expect(await retrieveKeys(channels)).toEqual(keysOf(...channels));
  });

  it("keeps the task and its channels when the user cancels", async () => {
    const channels = await createChannels(1);
    const t = await createReadTask(channels);
    await renderToolbar();
    await openDelete(t);
    fireEvent.click(screen.getByRole("checkbox", { name: /Also delete/ }));
    fireEvent.click(findButton("Cancel"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect((await client.tasks.retrieve(t.key)).key).toBe(t.key);
    expect(await retrieveKeys(channels)).toEqual(keysOf(...channels));
  });
});
