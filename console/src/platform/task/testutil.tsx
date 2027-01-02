// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  framer,
  group,
  mqtt,
  panel,
  project,
  query,
  rack,
  type resource,
  sift,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import {
  createPanelProject,
  createTestClient,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { Drift } from "@synnaxlabs/drift";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Status } from "@synnaxlabs/lyra/status";
import { Panel } from "@synnaxlabs/pluto";
import { latestSample } from "@synnaxlabs/pluto/ether";
import {
  caseconv,
  DataType,
  deep,
  id,
  sync,
  TimeSpan,
  TimeStamp,
  uuid,
} from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  type RenderOptions,
  type RenderResult,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  type FC,
  type PropsWithChildren,
  type ReactElement,
  useImperativeHandle,
} from "react";
import { describe, expect, it, onTestFailed, onTestFinished, TestRunner } from "vitest";
import type { z } from "zod";

import { Analytics } from "@/platform/analytics";
import { Device } from "@/platform/device";
import { Modals } from "@/platform/modals";
import type { Notifications } from "@/platform/notifications";
import { Forward } from "@/platform/notifications/testutil";
import type { Forms, FormTabProps } from "@/platform/task/Form";
import type { Integration } from "@/platform/task/integration";
import type { PlotChannels } from "@/platform/task/plot";
import { type Registry, RegistryProvider } from "@/platform/task/registry";
import type { CreateParams, UseCreate } from "@/platform/task/useCreate";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";
import {
  CaptureStatuses,
  createConsoleWrapper,
  createTestClientWithGrants,
  createTestStore,
  findDialogTriggerByText,
  getBySelector,
  getIconButton,
  HaulProvider,
  renderHookWithConsole,
  renderLazy,
  renderSuspended,
  renderWithConsole,
  type RenderWithConsoleOptions,
  type TestStore,
} from "@/testutil";

const defaultClient = createTestClient();

const TASK_FORM_READS = [
  task.TYPE_RESOURCE_ID,
  Device.SCOPE_RESOURCE_ID,
  rack.TYPE_RESOURCE_ID,
  channel.TYPE_RESOURCE_ID,
  panel.TYPE_RESOURCE_ID,
  project.TYPE_RESOURCE_ID,
  group.TYPE_RESOURCE_ID,
  mqtt.broker.TYPE_RESOURCE_ID,
  sift.environment.TYPE_RESOURCE_ID,
];

/**
 * Creates a client that may read and update tasks but only read channels, so specs can
 * check the channel-rename gates on task context menus.
 * @param reads - Further types the client may read, such as the servers of the task.
 */
export const createChannelReadOnlyClient = async (
  client: Synnax,
  reads: resource.ID[] = [],
): Promise<Synnax> =>
  await createTestClientWithGrants(client, {
    retrieve: [...TASK_FORM_READS, ...reads],
    update: [task.TYPE_RESOURCE_ID],
  });

/**
 * Creates a client that may read but not update tasks, so a task form stays in
 * preview mode.
 * @param reads - Further types the client may read, such as the servers of the task.
 * @param commands - The tasks that the client may update and send commands to.
 */
export const createTaskReadOnlyClient = async (
  client: Synnax,
  reads: resource.ID[] = [],
  commands: resource.ID[] = [],
): Promise<Synnax> =>
  await createTestClientWithGrants(client, {
    retrieve: [...TASK_FORM_READS, ...reads],
    ...(commands.length > 0 && {
      create: [framer.TYPE_RESOURCE_ID],
      update: commands,
    }),
  });

export type TaskFormValues = Record<string, unknown>;

export type FormRef = { current: PForm.ContextValue<z.ZodType> | null };

const TASK_ICON = <Icon.Task />;

export interface CreateRegistryOptions {
  /** Finds the channels to plot, by task type. */
  plotChannels?: Record<string, PlotChannels>;
  integrations?: Integration[];
}

/** Creates a task registry of the given plot channels and integrations. */
export const createRegistry = ({
  plotChannels = {},
  integrations = [],
}: CreateRegistryOptions = {}): Registry => {
  const getIntegration = (type: string): Integration | undefined =>
    integrations.find(({ prefix }) => prefix === type.split("_")[0]);
  return {
    getIcon: (type) => getIntegration(type)?.icon ?? TASK_ICON,
    parseType: (type) => type,
    getPlotChannels: (type) => plotChannels[type],
    getIntegration,
  };
};

const DEFAULT_REGISTRY = createRegistry();

/**
 * Renders a real Pluto Form context seeded with `values` and invokes `useValue` with
 * that context. Lets form-context task hooks (useKey, useStatus, useIsRunning) be
 * exercised in isolation without mounting the full task Form UI.
 */
export const renderTaskFormHook = async <R,>(
  values: TaskFormValues,
  useValue: (ctx: PForm.ContextValue<z.ZodType>) => R,
  schema?: z.ZodType,
) => {
  const useHarness = () => {
    const ctx = PForm.use<z.ZodType>({ values, schema });
    return { ctx, value: useValue(ctx) };
  };
  return await renderHookWithConsole(useHarness);
};

interface TaskFormProviderProps extends PropsWithChildren {
  values: TaskFormValues;
  mode?: PForm.Mode;
  formRef?: FormRef;
  /** Field schemas the form reads through, such as an optional field. */
  schema?: z.ZodType;
  /** The task registry; one that plots no task type by default. */
  registry?: Registry;
}

/**
 * Gives its children a real form with the values and a task registry. The form is
 * exposed through formRef if given.
 */
const TaskFormProvider = ({
  values,
  mode,
  formRef,
  schema,
  registry = DEFAULT_REGISTRY,
  children,
}: TaskFormProviderProps): ReactElement => {
  const ctx = PForm.use<z.ZodType>({ values, mode, schema });
  useImperativeHandle(formRef, () => ctx, [ctx]);
  return (
    <RegistryProvider registry={registry}>
      <PForm.Form {...ctx}>{children}</PForm.Form>
    </RegistryProvider>
  );
};
TaskFormProvider.displayName = "TaskFormProvider";

export interface CreateTaskStatusOverrides extends Partial<
  Omit<task.Status, "details">
> {
  details?: Partial<task.Status["details"]>;
}

/** Returns the frame of a task controls bar: the area around its status and actions. */
export const getControlsFrame = (container: HTMLElement): HTMLElement =>
  getBySelector<HTMLElement>(container, ".console-task-controls");

/** Builds a fully-populated task.Status, merging `overrides` over sane defaults. */
export const createTaskStatus = (
  overrides: CreateTaskStatusOverrides = {},
): task.Status => {
  const { details, ...rest } = overrides;
  return {
    key: id.create(),
    name: "Task Status",
    variant: "success",
    message: "Running smoothly",
    description: "",
    time: TimeStamp.now(),
    labels: [],
    ...rest,
    details: {
      running: false,
      cmd: "",
      configHash: "",
      ...details,
    },
  };
};

/**
 * The default value tree a task form is built around: a persisted-less task with an
 * empty channel list. Specs merge their own top-level fields and `config` over this.
 * The status mirrors what core writes for a task that has never been deployed.
 */
const DEFAULT_TASK_FORM_VALUES: TaskFormValues = {
  key: undefined,
  name: "Test Task",
  type: "test",
  configHash: "",
  tares: [],
  status: createTaskStatus({
    variant: "disabled",
    message: "Task not deployed",
  }),
  config: { channels: [] },
};

export interface CreatedPanel {
  /** The client whose cache holds the created panel doc. */
  client: Synnax;
  /** The project of the panel, which the session selects. */
  project: project.Key;
  panelKey: panel.Key;
  /** Keys of the tabs seeded into the panel's single leaf, in order. */
  tabKeys: panel.TabKey[];
}

/**
 * Creates a single-leaf panel doc holding the given tabs on the Core and selects it in
 * the session store, so Panel.useOpenTab and the tab-scoped panel hooks resolve against
 * it through the client's cache.
 */
export const createSelectedPanel = async (
  store: TestStore,
  client: Synnax,
  tabs: panel.Tab[] = [],
  key: panel.Key = uuid.create(),
): Promise<CreatedPanel> => {
  const doc = panel.panelZ.parse({
    key,
    name: uniqueName("panel"),
    root: { variant: "leaf", tabs },
  });
  const project = await createPanelProject(client);
  await client.panels.create({ ...doc, project });
  // Prime the query cache the way the mosaic's retrieve does, and keep the
  // answer live for the test: unsubscribed answers go stale by design.
  onTestFinished(client.panels.watch(doc.key).onChange(() => {}));
  await client.panels.retrieve(doc.key);
  act(() => {
    store.dispatch(Session.Project.select(project));
    store.dispatch(
      Session.Panel.select({ key: doc.key, windowKey: Drift.MAIN_WINDOW }),
    );
  });
  return { client, project, panelKey: doc.key, tabKeys: tabs.map((t) => t.key) };
};

/**
 * Polls the cached panel doc until a resource tab for a task appears anywhere in it,
 * then returns the task key it points at. Create-then-open flows insert a new tab
 * rather than mutating the seeded one, so every leaf tab is scanned.
 */
export const awaitTaskResourceTab = async ({
  client,
  panelKey,
}: CreatedPanel): Promise<task.Key> =>
  await waitFor(() => {
    const cached = client.panels.watch(panelKey).getCached();
    if (!query.isLive(cached)) throw new Error("panel doc not found");
    const doc = cached;
    const tabs: panel.Tab[] = [];
    const visit = (node: panel.Node): void => {
      if (node.variant === "leaf") tabs.push(...node.tabs);
      else {
        visit(node.first);
        visit(node.last);
      }
    };
    visit(doc.root);
    const match = tabs.find(
      (t) => t.variant === "resource" && t.resource.type === task.TYPE_RESOURCE_ID.type,
    );
    if (match == null || match.variant !== "resource")
      throw new Error("task resource tab not found");
    return match.resource.key;
  });

/**
 * Creates a task through a create hook, the way the command palette does.
 * @returns The created task, parsed with the given schemas.
 */
export const createWithHook = async <S extends task.Schemas>(
  useCreate: UseCreate,
  schemas: S,
  params?: CreateParams,
): Promise<task.Task<S>> => {
  const store = await createTestStore();
  const created = await createSelectedPanel(store, defaultClient);
  const { result } = await renderHookWithConsole(useCreate, {
    client: defaultClient,
    store,
  });
  act(() => result.current(params));
  const key = await awaitTaskResourceTab(created);
  return await defaultClient.tasks.retrieve({ key, schemas });
};

export interface RenderInTaskFormOptions
  extends RenderWithConsoleOptions, Pick<TaskFormProviderProps, "schema" | "registry"> {
  values?: TaskFormValues;
  mode?: PForm.Mode;
}

export interface RenderInTaskFormResult extends RenderResult {
  store: TestStore;
  form: FormRef;
  tabKey: panel.TabKey;
}

interface PanelScopesProps extends PropsWithChildren {
  panelKey: panel.Key;
  tabKey: panel.TabKey;
}

/**
 * Provides the Pluto panel and tab scopes the way the panel mosaic does, so
 * tab-scoped hooks (Session.Panel.useSelectIsTabFocused, panel view args) resolve.
 */
const PanelScopes = ({ panelKey, tabKey, children }: PanelScopesProps) => (
  <Panel.Scope.Provider value={panelKey}>
    <Panel.TabScope.Provider value={tabKey}>{children}</Panel.TabScope.Provider>
  </Panel.Scope.Provider>
);

/**
 * Renders `ui` inside a real Pluto Form context wired into the full console provider
 * stack. Composes `renderWithConsole` and `TaskFormProvider`. The returned `form` ref
 * exposes the live form context so specs can read (`form.current!.get(path).value`) and
 * write (`form.current!.set(path, v)`) form state directly. `values` is merged over
 * `DEFAULT_TASK_FORM_VALUES` (top-level fields and `config` shallow-merged).
 */
export const renderInTaskForm = async (
  ui: ReactElement,
  options: RenderInTaskFormOptions = {},
): Promise<RenderInTaskFormResult> => {
  const { values, mode, schema, registry, ...rest } = options;
  const formRef: FormRef = { current: null };
  const defaultConfig = DEFAULT_TASK_FORM_VALUES.config as TaskFormValues;
  const merged: TaskFormValues = {
    ...DEFAULT_TASK_FORM_VALUES,
    ...values,
    config: { ...defaultConfig, ...(values?.config ?? {}) },
  };
  const tabKey = uuid.create();
  const result = await renderWithConsole(
    <PanelScopes panelKey={uuid.create()} tabKey={tabKey}>
      <TaskFormProvider
        values={merged}
        mode={mode}
        formRef={formRef}
        schema={schema}
        registry={registry}
      >
        {ui}
      </TaskFormProvider>
    </PanelScopes>,
    rest,
  );
  return { ...result, form: formRef, tabKey };
};

interface PlanOptions {
  key: task.Key;
  /** The config that the answer is about. */
  config: unknown;
}

const SLOT_ANSWERS = "slotAnswers";

/**
 * Gives client an answer of the Core with the planned name of each channel path.
 * @returns the key of the task that the answer is about, for the values of its form.
 */
export const planChannelNames = (
  client: Synnax,
  names: [deep.Target<channel.Key>, string][],
  { key = uuid.create(), config = {} }: Partial<PlanOptions> = {},
): task.Key => {
  const slots = names.map(([path, name]) => [
    String(path),
    {
      path: String(path).split(deep.SEPARATOR),
      name,
      dataType: DataType.FLOAT32,
      accepts: [DataType.FLOAT32],
    },
  ]);
  client.tasks[SLOT_ANSWERS].set(key, {
    key,
    config,
    slots: Object.fromEntries(slots),
  });
  return key;
};

/** Waits until the Core has named the channels of the task. */
export const awaitChannelSlots = async (client: Synnax, key: task.Key): Promise<void> =>
  await waitFor(() =>
    expect(client.tasks.channelSlots.watch(key).getCached()).toBeTruthy(),
  );

export interface RenderInTaskFormWithClientOptions extends RenderInTaskFormOptions {
  client?: Synnax | null;
}

export interface RenderInTaskFormWithClientResult extends RenderInTaskFormResult {
  /** The console wrapper backing the render, for seeding panel docs. */
  wrapper: FC<PropsWithChildren>;
  /** Key of the panel scope the form is rendered under, for seeding it as selected. */
  panelKey: panel.Key;
}

/**
 * Like renderInTaskForm, but backs the Console provider stack with the given client so
 * components that reach for Synnax.use() (e.g. Controls issuing task commands) see it.
 */
export const renderInTaskFormWithClient = async (
  ui: ReactElement,
  options: RenderInTaskFormWithClientOptions = {},
): Promise<RenderInTaskFormWithClientResult> => {
  const {
    client = null,
    values,
    mode,
    schema,
    registry,
    preloadedState,
    store,
    ...rest
  } = options;
  const formRef: FormRef = { current: null };
  const defaultConfig = DEFAULT_TASK_FORM_VALUES.config as TaskFormValues;
  const merged: TaskFormValues = {
    ...DEFAULT_TASK_FORM_VALUES,
    ...values,
    config: { ...defaultConfig, ...(values?.config ?? {}) },
  };
  const { wrapper, store: resolvedStore } = await createConsoleWrapper({
    client,
    preloadedState,
    store,
    telemetry: true,
    additionalRegistry: latestSample.REGISTRY,
  });
  const panelKey = uuid.create();
  const tabKey = uuid.create();
  const result = await renderSuspended(
    <PanelScopes panelKey={panelKey} tabKey={tabKey}>
      <TaskFormProvider
        values={merged}
        mode={mode}
        formRef={formRef}
        schema={schema}
        registry={registry}
      >
        {ui}
      </TaskFormProvider>
    </PanelScopes>,
    { wrapper, ...rest },
  );
  return { ...result, store: resolvedStore, form: formRef, tabKey, panelKey, wrapper };
};

export interface RenderTaskFormTabOptions extends Pick<RenderOptions, "onCaughtError"> {
  /** Client backing the Console wrapper; falls back to a shared test client. */
  client?: Synnax | null;
  /** Client the Console renders as; the panel and task are created with `client`. */
  as?: Synnax;
  /** Key of the task row the form edits. */
  taskKey?: task.Key;
  /** Row to create and open when `taskKey` is omitted. */
  task?: task.New;
  /**
   * When provided, a CaptureStatuses probe is mounted alongside the renderer and this
   * callback receives the notification list on every change.
   */
  onStatuses?: (statuses: Status.NotificationSpec[]) => void;
  /**
   * When provided, the Console notifies the status writes of the Core by these rules,
   * as the main window does.
   */
  forward?: Notifications.Rules;
  /** Receives every event the form reports; discards them by default. */
  analytics?: Analytics.Sink;
  /** The tree items, which give a device select its menu. None by default. */
  items?: Tree.Items;
}

export interface RenderTaskFormTabResult extends RenderResult, CreatedPanel {
  store: TestStore;
  tabKey: panel.TabKey;
}

interface Step {
  name: string;
  start: number;
  end?: number;
}

const stepsByTest = new WeakMap<object, Step[]>();

const formatStep = ({ name, start, end }: Step, now: number): string =>
  end == null
    ? `${name} still waiting after ${Math.round(now - start)} ms`
    : `${name} ${Math.round(end - start)} ms`;

/**
 * Runs a wait of a task form spec and records how long it took, so a test that fails,
 * a timeout included, reports the step it waited on.
 */
const step = async <T,>(name: string, run: () => Promise<T>): Promise<T> => {
  const test = TestRunner.getCurrentTest();
  if (test == null) return await run();
  let steps = stepsByTest.get(test);
  if (steps == null) {
    const recorded: Step[] = [];
    stepsByTest.set(test, recorded);
    onTestFailed(() => {
      const now = performance.now();
      const report = recorded.map((s) => formatStep(s, now)).join("; ");
      const line = `task form steps of "${test.name}": ${report}`;
      // The console check fails a test on console output, so under Node the report
      // writes to stderr. A browser spec has no process, and its test already failed.
      if (typeof process === "undefined") console.error(line);
      else process.stderr.write(`${line}\n`);
    });
    steps = recorded;
  }
  const entry: Step = { name, start: performance.now() };
  steps.push(entry);
  try {
    return await run();
  } finally {
    entry.end = performance.now();
  }
};

/**
 * Renders a Task.wrapForm tab the way the task panel entry does: seeds a panel doc
 * whose single leaf holds a resource tab for the task, then mounts the form inside the
 * panel and tab scopes within the full console provider stack. The drag and drop
 * provider, a resource tree, and a modal stack render around the panel, as in a window.
 */
export const renderTaskFormTab = async (
  Form: FC<FormTabProps>,
  options: RenderTaskFormTabOptions = {},
): Promise<RenderTaskFormTabResult> =>
  await step("form load", async () => await renderTaskFormTabSteps(Form, options));

const renderTaskFormTabSteps = async (
  Form: FC<FormTabProps>,
  options: RenderTaskFormTabOptions,
): Promise<RenderTaskFormTabResult> => {
  const {
    onStatuses,
    forward,
    onCaughtError,
    analytics = Analytics.NOOP,
    items = {},
  } = options;
  const client = options.client ?? defaultClient;
  const as = options.as ?? client;
  const taskKey =
    options.taskKey ??
    (options.task == null
      ? ""
      : (await client.tasks.create(options.task, undefined, { renameIfTaken: true }))
          .key);
  // The forwarder misses a status that the Core writes before its stream is live.
  if (forward != null) await waitForStreamLive(as.connection);
  const store = await createTestStore();
  const { wrapper } = await createConsoleWrapper({
    client: as,
    store,
    // A running task shows the newest value of an input.
    additionalRegistry: latestSample.REGISTRY,
    telemetry: true,
  });
  const tab: panel.Tab = {
    variant: "resource",
    key: uuid.create(),
    resource: task.resourceID(taskKey),
  };
  const created = await createSelectedPanel(store, client, [tab]);
  if (as !== client) {
    // The panel scopes resolve against the rendering client's cache, so prime it
    // the same way createSelectedPanel primes the creating client's.
    onTestFinished(as.panels.watch(created.panelKey).onChange(() => {}));
    await as.panels.retrieve(created.panelKey);
  }
  const result = await renderLazy(
    <Analytics.Provider sink={analytics}>
      <RegistryProvider registry={DEFAULT_REGISTRY}>
        <HaulProvider>
          <Tree.Provider items={items}>
            <Modals.Stack />
            <PanelScopes panelKey={created.panelKey} tabKey={tab.key}>
              <Form taskKey={taskKey} />
              {onStatuses != null && <CaptureStatuses onStatuses={onStatuses} />}
            </PanelScopes>
            {forward != null && <Forward rules={forward} />}
          </Tree.Provider>
        </HaulProvider>
      </RegistryProvider>
    </Analytics.Provider>,
    { wrapper, onCaughtError },
  );
  return { ...result, ...created, store, tabKey: tab.key };
};

/**
 * Loads the modules of a domain's lazy task forms. Await it at the top level of a spec
 * file, so the cold load runs while the file imports, which no timeout bounds.
 */
export const preloadForms = async (forms: Forms): Promise<void> => {
  await Promise.all(Object.values(forms).map(async (Form) => await Form.preload()));
};

/**
 * Waits for a wrapForm task form to leave preview mode. The form renders read-only
 * until the update grant lands, and a preview field renders static text in place of
 * its input, so a spec that queries a field on the first render races the grant. Call
 * it from the render helper of any spec that queries form fields.
 */
export const awaitEditableForm = async (): Promise<void> => {
  // The selected entry can have a Name field too, which comes after the task's.
  await waitFor(() =>
    expect(screen.getAllByRole("textbox", { name: "Name" })[0]).toBeEnabled(),
  );
};

/**
 * Waits for the task form's start button to leave its loading/disabled state, then
 * clicks it to run the deploy pipeline. Pluto buttons swallow clicks while disabled,
 * so clicking without the wait races the form's initial query.
 */
export const clickDeploy = async (container: HTMLElement): Promise<void> =>
  await step("clickDeploy", async () => {
    const button = await waitFor(() => {
      const b = getIconButton(container, "play");
      if (b.getAttribute("aria-disabled") === "true")
        throw new Error("start button is disabled");
      return b;
    });
    // The click can re-render form parts that still suspend on their first query.
    await act(async () => fireEvent.click(button));
  });

/**
 * Clicks Start on a task that cannot start, then waits until Start is enabled again, so
 * a toast that the start raised has shown.
 */
export const clickFailedDeploy = async (container: HTMLElement): Promise<void> => {
  await clickDeploy(container);
  await waitFor(() => {
    const b = getIconButton(container, "play");
    if (b.getAttribute("aria-disabled") === "true") throw new Error("still starting");
  });
  await act(async () => {});
};

/** Expects the line under a channel list to show the text and to describe the field. */
export const expectRowError = async (
  field: Element | null,
  text: string,
): Promise<void> => {
  const { id } = await screen.findByText(text, { ignore: "[hidden]" });
  expect(field?.getAttribute("aria-invalid")).toBe("true");
  expect(field?.getAttribute("aria-describedby")).toBe(id);
};

/** Expects the line of the list to show the error, tied to the name in its item. */
export const expectNameError = async (name: string, error: RegExp): Promise<void> => {
  const { id } = await screen.findByText(error, { ignore: "[hidden]" });
  const shown = await screen.findByText(name, { selector: "[role='option'] *" });
  expect(shown.getAttribute("aria-describedby")).toBe(id);
};

/** Matches the toast of a start that failed. */
export const START_FAILURE = expect.objectContaining({
  message: "Failed to start task",
});

/** @returns how many saves of the task the form reported as failed. */
export const countFailedSaves = (statuses: Status.NotificationSpec[]): number =>
  statuses
    .filter(({ message }) => message === "Failed to save change")
    .reduce((n, { count }) => n + count, 0);

/**
 * Finds the channel list row showing the text, such as a port or a channel name. The
 * details header for the selected channel shows the same text, so a plain text query is
 * ambiguous.
 */
export const findChannelListItem = async (text: string): Promise<HTMLElement> =>
  await waitFor(() => {
    const match = screen
      .getAllByRole("option")
      .find((row) => within(row).queryByText(text) != null);
    assertDefined(match, `channel list item showing "${text}" not found`);
    return match;
  });

/**
 * Gets the button under the channel list that adds a channel. The empty details pane
 * shows an action of the same name.
 */
export const getAddChannelButton = (): HTMLElement => {
  const list = document.querySelector<HTMLElement>(".console-channel-list");
  assertDefined(list, "channel list not found");
  return within(list).getByRole("button", { name: "Add channel" });
};

/**
 * Finds the button with name under the list of a task form's panes. The empty details
 * pane shows an action of the same name.
 */
export const findListButton = async (name: string): Promise<HTMLElement> => {
  const list = await waitFor(() =>
    getBySelector<HTMLElement>(document, ".console-panes__list"),
  );
  return await within(list).findByRole("button", { name });
};

/**
 * Clicks the button with name under the list of a task form's panes once it is
 * enabled. A form can disable it while a query loads, and a disabled button swallows
 * the click.
 */
export const clickListButton = async (name: string): Promise<void> => {
  const button = await findListButton(name);
  await waitFor(() => expect(button.getAttribute("aria-disabled")).toBeNull());
  fireEvent.click(button);
};

/** Finds the details pane of a task form's panes. */
export const findDetailsPane = async (): Promise<HTMLElement> =>
  await waitFor(() => getBySelector<HTMLElement>(document, ".console-panes__details"));

/** Finds the button with name in the details pane of a task form's panes. */
export const findDetailsButton = async (name: string): Promise<HTMLElement> =>
  await within(await findDetailsPane()).findByRole("button", { name });

/** Finds the note under the channel list that shows the message, and its variant. */
export const findChannelListNote = async (
  message: string,
): Promise<{ note: HTMLElement; variant?: "error" | "warning" | "info" }> => {
  const text = await screen.findByText(message);
  const note = text.closest<HTMLElement>(".console-channel-list__status");
  assertDefined(note, `channel list note showing "${message}" not found`);
  const variant = (["error", "warning", "info"] as const).find((v) =>
    note.classList.contains(`lyra--${v}`),
  );
  return { note, variant };
};

/** @returns the status that a channel list item shows, or undefined for none. */
export const getChannelItemStatus = (
  item: HTMLElement,
): "error" | "warning" | undefined => {
  if (item.classList.contains("console-channel-item--error")) return "error";
  if (item.classList.contains("console-channel-item--warning")) return "warning";
  return undefined;
};

/**
 * Opens the dialog select whose trigger currently shows triggerText and clicks the
 * option showing optionText. Options are queried inside the open dialog, since the
 * option's text may also appear on other closed triggers in the form.
 *
 * @param search - The placeholder of the dialog's search field. Other specs share the
 * Core, so the first page of a list of Core records can leave the option out. With it,
 * the option is searched for and clicked once the search answers.
 */
export const selectFromDropdown = async (
  triggerText: string,
  optionText: string,
  search?: string,
): Promise<void> => {
  await pickFrom(await findDialogTriggerByText(triggerText), optionText, search);
};

/** Picks an existing channel in the channel select that trigger opens. */
export const pickChannel = async (trigger: HTMLElement, name: string): Promise<void> =>
  await pickFrom(trigger, name, "Search channels...");

/**
 * @returns the trigger of the first select in the section of the details with the
 * title, such as "Command channel".
 */
export const findSectionSelect = async (title: string): Promise<HTMLElement> => {
  const heading = await screen.findByRole("heading", { name: title });
  const section = heading.closest<HTMLElement>(".lyra-form-section");
  if (section == null) throw new Error(`${title} is not the title of a section`);
  return within(section).getAllByRole("button")[0];
};

const pickFrom = async (
  trigger: HTMLElement,
  optionText: string,
  search?: string,
): Promise<void> => {
  // Opening the list and searching it render parts that can suspend on a query.
  await act(async () => fireEvent.click(trigger));
  const dialog = await waitFor(() => {
    const dialogs = screen.getAllByRole("dialog");
    return dialogs[dialogs.length - 1];
  });
  if (search != null) {
    const input = within(dialog).getByPlaceholderText(search);
    await act(async () => fireEvent.change(input, { target: { value: optionText } }));
  }
  const option = await waitFor(() => {
    if (search == null) return within(dialog).getByText(optionText);
    const [first, ...rest] = within(within(dialog).getByRole("listbox")).queryAllByRole(
      "option",
    );
    if (first?.textContent?.includes(optionText) !== true || rest.length > 0)
      throw new Error(`the search for ${optionText} has not answered`);
    return first;
  });
  // A new value can re-render form parts that suspend on their first query.
  await act(async () => fireEvent.click(option));
};

/**
 * Reads command-channel frames until one carries a command for taskKey, and of the
 * given type if there is one, so parallel suites writing their own task commands cannot
 * interfere. Rejects after 10 seconds so a command that never arrives names itself
 * instead of hitting the test timeout.
 */
export const awaitCommand = async (
  streamer: framer.Streamer,
  taskKey: task.Key,
  type?: string,
): Promise<task.Command> => {
  const read = async (): Promise<task.Command> => {
    for (;;) {
      const frame = await streamer.read();
      for (const sample of frame.get(task.COMMAND_CHANNEL_NAME)) {
        const cmd = task.commandZ.parse(caseconv.snakeToCamel(sample));
        if (cmd.task === taskKey && (type == null || cmd.type === type)) return cmd;
      }
    }
  };
  return await step(
    "awaitCommand",
    async () =>
      await sync.withTimeout(
        read(),
        TimeSpan.seconds(10),
        () => new Error(`no command for task ${taskKey} received within 10s`),
      ),
  );
};

/**
 * Runs the action, then answers the tare command that it sends to the task as a Driver
 * does, and resolves with the arguments of the command.
 */
export const awaitTare = async (
  client: Synnax,
  taskKey: task.Key,
  action: () => Promise<void>,
): Promise<unknown> => {
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  try {
    await action();
    const cmd = await awaitCommand(streamer, taskKey, "tare");
    await client.statuses.set(
      createTaskStatus({
        owner: task.resourceID(taskKey),
        details: { cmd: cmd.key, running: true },
      }),
    );
    return cmd.args;
  } finally {
    streamer.close();
  }
};

/**
 * Clicks the form's deploy button, waits for the resulting start command, then returns
 * the persisted task. The streamer opens before the click because deploy saves the task
 * and issues the command in one pass.
 */
export const deployAndAwaitTask = async <S extends task.Schemas = task.Schemas>(
  client: Synnax,
  container: HTMLElement,
  key: task.Key,
  schemas?: S,
): Promise<task.Task<S>> => {
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  try {
    await clickDeploy(container);
    await awaitCommand(streamer, key);
  } finally {
    streamer.close();
  }
  return await client.tasks.retrieve({ key, schemas });
};

/**
 * Writes the status a Driver reports while a task runs the config with the given hash.
 * A hash other than the task's own marks the task as drifted.
 */
export const reportTaskRunning = async (
  client: Synnax,
  tsk: task.Task,
  configHash: string = tsk.configHash,
): Promise<void> => {
  await client.statuses.set(
    createTaskStatus({
      owner: task.resourceID(tsk.key),
      details: { running: true, configHash, rack: tsk.rack },
    }),
  );
};

/**
 * Writes the status a Driver reports once a task has stopped. Specs run without a
 * Driver, so a start command otherwise leaves the task mid-start forever and the
 * form offers no way to deploy again.
 */
export const reportTaskStopped = async (
  client: Synnax,
  tsk: task.Payload,
): Promise<void> => {
  await client.statuses.set(
    createTaskStatus({
      owner: task.resourceID(tsk.key),
      message: "Task stopped",
      details: { running: false, configHash: tsk.configHash },
    }),
  );
};

export interface CommandAnswer extends Omit<CreateTaskStatusOverrides, "details"> {
  /** Answers only a command of this type. Commands of any other type go unanswered. */
  type?: string;
  /** The data the answer carries in its details. */
  data?: unknown;
}

/**
 * Answers cmd as a Driver does, with a success status unless answer overrides its
 * fields.
 */
export const answerCommand = async (
  client: Synnax,
  tsk: task.Task,
  cmd: task.Command,
  { data, ...answer }: Omit<CommandAnswer, "type"> = {},
): Promise<void> => {
  await client.statuses.set(
    createTaskStatus({
      ...answer,
      owner: task.resourceID(tsk.key),
      details: { cmd: cmd.key, rack: tsk.rack, data },
    }),
  );
};

/**
 * Answers the next command sent to the task as a Driver does, with a success status
 * unless answer overrides its fields. Specs run without a Driver, so a caller that
 * waits for the answer otherwise times out. Resolves once it listens, with a promise
 * that resolves with the command after the answer is written.
 */
export const answerNextCommand = async (
  client: Synnax,
  tsk: task.Task,
  { type, ...answer }: CommandAnswer = {},
): Promise<{ answered: Promise<task.Command> }> => {
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  const respond = async (): Promise<task.Command> => {
    try {
      const cmd = await awaitCommand(streamer, tsk.key, type);
      await answerCommand(client, tsk, cmd, answer);
      return cmd;
    } finally {
      streamer.close();
    }
  };
  return { answered: respond() };
};

/**
 * Answers each command sent to the tasks as a Driver does, with the answer that answers
 * holds for its type, else a success status. Resolves once it listens, with a promise
 * that resolves with the commands once it answers one of the type last. Rejects after
 * 10 seconds without one.
 */
export const answerCommandsUntil = async (
  client: Synnax,
  tasks: task.Task[],
  last: string,
  answers: Record<string, Omit<CommandAnswer, "type">> = {},
): Promise<{ answered: Promise<task.Command[]> }> => {
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  const respond = async (): Promise<task.Command[]> => {
    const commands: task.Command[] = [];
    for (;;) {
      const frame = await streamer.read();
      for (const sample of frame.get(task.COMMAND_CHANNEL_NAME)) {
        const cmd = task.commandZ.parse(caseconv.snakeToCamel(sample));
        const tsk = tasks.find((t) => t.key === cmd.task);
        if (tsk == null) continue;
        commands.push(cmd);
        await answerCommand(client, tsk, cmd, answers[cmd.type]);
        if (cmd.type === last) return commands;
      }
    }
  };
  const answered = sync
    .withTimeout(
      respond(),
      TimeSpan.seconds(10),
      () => new Error(`no ${last} command received within 10s`),
    )
    .finally(() => streamer.close());
  return { answered };
};

/** Finds the single text input rendered by a task form field. */
export const findFieldInput = (): HTMLInputElement =>
  screen.getByRole<HTMLInputElement>("textbox");

/** Commits `value` into a text or numeric field input by changing and blurring it. */
export const commitFieldInput = (input: HTMLInputElement, value: string): void => {
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

/**
 * Whether the redeploy button is collapsed rather than revealed. A collapsed button
 * stays mounted under aria-hidden, which drops it out of role queries.
 */
export const isRedeployHidden = (): boolean =>
  screen.queryByRole("button", { name: "Redeploy" }) == null;

/**
 * Waits for the redeploy button to be revealed and enabled, then clicks it. The button
 * stays mounted while hidden and Pluto buttons swallow clicks while disabled, so
 * clicking without the wait races the drift computation and the form's initial query.
 */
export const clickRedeploy = async (): Promise<void> => {
  const button = await waitFor(() => {
    const b = screen.getByRole("button", { name: "Redeploy" });
    if (b.getAttribute("aria-disabled") === "true")
      throw new Error("redeploy button is disabled");
    return b;
  });
  fireEvent.click(button);
};

/** Hovers Redeploy once it shows, then waits for its tooltip to read text. */
export const expectRedeployTooltip = async (text: string): Promise<void> => {
  const button = await waitFor(() => screen.getByRole("button", { name: "Redeploy" }));
  fireEvent.pointerOver(button, { pointerType: "mouse" });
  await waitFor(async () =>
    expect((await screen.findByRole("tooltip")).textContent).toBe(text),
  );
};

/**
 * Declares a spec for each form that a stale running task names its device in the
 * tooltip of Redeploy.
 */
export const describeRedeploy = (client: Synnax, forms: Forms): void => {
  describe("Redeploy", () => {
    it.each(Object.entries(forms))(
      "should name the device in the tooltip of an %s task",
      async (type, Form) => {
        const draft = await client.tasks.create({
          name: uniqueName("redeploy"),
          type,
          config: {},
        });
        await renderTaskFormTab(Form, { client, taskKey: draft.key });
        await reportTaskRunning(client, draft, "stale");
        await expectRedeployTooltip(
          "This task or its device changed since deploy. Redeploy to apply.",
        );
      },
    );
  });
};
