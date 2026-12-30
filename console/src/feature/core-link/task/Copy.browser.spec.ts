// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, status, type task, TimeStamp, user } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestUser,
  newStoredChannel,
  testCoreAddress,
} from "@synnaxlabs/client/testutil";
import { TimeRange, TimeSpan, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import {
  afterEach,
  assert,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

import { CoreLink } from "@/feature/core-link";
import { createIdleLink } from "@/platform/core-link/testutil";
import {
  answerNextCommand,
  awaitEditableForm,
  clickDeploy,
  createTaskReadOnlyClient,
  deployAndAwaitTask,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { Session } from "@/session";
import { createCore } from "@/session/core/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

await preloadForms(CoreLink.Task.FORMS);

/** Links the test Core to itself, so it is also the Core that gets the copy. */
const linkToItself = async (): Promise<link.Link> => {
  const [role] = await client.access.roles.retrieve({
    where: { name: { eq: "Engineer" } },
  });
  const { user: visitor } = await createTestUser(client, { role: role.key });
  const { token } = await client.auth.apiKeys.create({
    name: "Link",
    subject: user.resourceID(visitor.key),
  });
  const { key: secret } = await client.secrets.create({
    name: uniqueName("API key"),
    source: "stored",
    value: token,
  });
  return await client.links.create({
    name: uniqueName("Central"),
    route: {
      type: "dial",
      address: testCoreAddress(),
      transport: { type: "plaintext" },
    },
    secret,
  });
};

describe("Copy form", () => {
  let target: link.Link;

  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    target = await linkToItself();
  });

  const createTask = async (
    sources: link.copy.Source[],
    to: link.Key = target.key,
    from: TimeStamp = TimeStamp.ZERO,
  ): Promise<task.Task<CoreLink.Task.CopySchemas>> =>
    await client.tasks.create(
      {
        name: "Copy to another Core",
        type: CoreLink.Task.COPY_TYPE,
        config: CoreLink.Task.COPY_SCHEMAS.config.parse({ link: to, sources, from }),
      },
      CoreLink.Task.COPY_SCHEMAS,
      { renameIfTaken: true },
    );

  /** Answers for the Core what the start of a copy would do on the other one. */
  const answerPlan = (plan: (config: link.copy.Config) => Partial<link.copy.Plan>) =>
    vi
      .spyOn(client.links.copies, "plan")
      .mockImplementation(async (config) =>
        link.copy.planZ.parse(await Promise.resolve(plan(config))),
      );

  beforeEach(() => {
    answerPlan(() => ({}));
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  const renderCopy = async (taskKey: task.Key) => {
    const rendered = await renderTaskFormTab(
      CoreLink.Task.FORMS[CoreLink.Task.COPY_TYPE],
      { client, taskKey },
    );
    await awaitEditableForm();
    return rendered;
  };

  const report = async (
    taskKey: task.Key,
    sent: TimeStamp,
    start: TimeStamp = TimeStamp.ZERO,
    projects: link.copy.ProjectPair[] = [],
    readBack?: TimeRange,
  ): Promise<void> => {
    const { clusterKey } = client.connection.status.details;
    await client.statuses.set(
      status.create<typeof link.copy.detailsZ>({
        key: `${CoreLink.Task.PROGRESS_KEY_PREFIX}${clusterKey}`,
        variant: "success",
        name: target.name,
        message: "Copying",
        description: "The other Core has a copy of 3 channels.",
        details: {
          task: taskKey,
          link: target.key,
          store: "a store",
          start,
          positions: [
            { sent: start, channels: [1] },
            { sent, channels: [2, 3] },
          ],
          projects,
          fills: [],
          deleted: [],
          lost: [],
          deletes: [],
          readBack,
        },
      }),
    );
  };

  it("should show the Core that gets the copy, what to copy, and the start", async () => {
    const { key } = await createTask([
      { every: 1, aggregation: "decimate", excluded: false },
    ]);
    await renderCopy(key);
    expect(await findDialogTriggerByText(target.name)).toBeTruthy();
    expect(await screen.findByRole("tree", { name: "What to copy" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "All stored data" })).toBeTruthy();
    expect(screen.queryByText("Progress")).toBeNull();
  });

  it("should store the choices and start", async () => {
    const ch = await newStoredChannel(client);
    const { key } = await createTask([
      {
        item: { type: "channel", channel: ch.key },
        every: 10,
        aggregation: "decimate",
        excluded: false,
      },
    ]);
    const { container } = await renderCopy(key);
    const before = TimeStamp.now();
    fireEvent.click(await screen.findByRole("button", { name: "A time" }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Deleted samples/ }));
    const { config, rack } = await deployAndAwaitTask(
      client,
      container,
      key,
      CoreLink.Task.COPY_SCHEMAS,
    );
    // The Core places the task on its own rack.
    const [own] = await client.racks.retrieve({ where: { embedded: { eq: true } } });
    expect(rack).toEqual(own.key);
    expect(config.keepsDeleted).toBe(true);
    expect(config.from.span(before).lessThan(TimeSpan.minutes(1))).toBe(true);
    expect(config.sources).toEqual([
      {
        item: { type: "channel", channel: ch.key },
        every: 10,
        aggregation: "decimate",
        excluded: false,
      },
    ]);
  });

  it("should show the stored start time", async () => {
    const from = new TimeStamp([2026, 3, 14], "UTC").add(TimeSpan.hours(12));
    const { key } = await createTask(
      [{ every: 1, aggregation: "decimate", excluded: false }],
      target.key,
      from,
    );
    await renderCopy(key);
    expect(await screen.findByText(/Mar 14/)).toBeTruthy();
  });

  it("should not start while nothing is selected", async () => {
    const { key } = await createTask([
      { every: 1, aggregation: "decimate", excluded: true },
    ]);
    const { container } = await renderCopy(key);
    await clickDeploy(container);
    expect(await screen.findByText("Choose something to copy")).toBeTruthy();
  });

  describe("projects", () => {
    const WHOLE: link.copy.Source[] = [
      { every: 1, aggregation: "decimate", excluded: false },
    ];

    it("should show a new project, and take another one that a person picks", async () => {
      const here = await client.projects.create({ name: uniqueName("Engine tests") });
      const there = await client.projects.create({ name: uniqueName("Archive") });
      const plan = answerPlan(({ projects: [picked] }) => ({
        projects: [
          picked == null
            ? { project: here.key, name: here.name }
            : { ...picked, name: there.name },
        ],
      }));
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      const trigger = await screen.findByText(`${here.name} (new)`);
      fireEvent.click(trigger);
      fireEvent.click(await screen.findByRole("option", { name: there.name }));
      await waitFor(() =>
        expect(plan.mock.lastCall?.[0].projects).toEqual([
          { project: here.key, there: there.key },
        ]),
      );
      await waitFor(() => expect(screen.queryByText(`${here.name} (new)`)).toBeNull());
      screen.getByText(there.name);
    });

    it("should leave out the channel of a taken path when asked", async () => {
      const ch = await newStoredChannel(client);
      const plan = answerPlan(({ sources }) => ({
        taken: sources.some(({ excluded }) => excluded)
          ? []
          : [{ path: ch.name, channels: [ch.key], reason: "Another channel has it" }],
      }));
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      await screen.findByText("1 path is taken there");
      screen.getByText("Another channel has it");
      fireEvent.click(screen.getByRole("button", { name: `Do not copy ${ch.name}` }));
      await waitFor(() => expect(screen.queryByText(/taken there/)).toBeNull());
      expect(plan.mock.lastCall?.[0].sources).toEqual([
        ...WHOLE,
        {
          item: { type: "channel", channel: ch.key },
          every: 1,
          aggregation: "decimate",
          excluded: true,
        },
      ]);
    });

    it("should leave out the channels of every taken path at once", async () => {
      const plan = answerPlan(({ sources }) => ({
        taken: sources.some(({ excluded }) => excluded)
          ? []
          : [
              { path: "a.b", channels: [1], reason: "Taken" },
              { path: "a.c", channels: [2, 3], reason: "Taken" },
            ],
      }));
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      await screen.findByText("2 paths are taken there");
      fireEvent.click(screen.getByRole("button", { name: "Do not copy any" }));
      await waitFor(() => expect(screen.queryByText(/taken there/)).toBeNull());
      const excluded = plan.mock.lastCall?.[0].sources.filter((s) => s.excluded);
      expect(excluded?.map(({ item }) => item)).toEqual(
        [1, 2, 3].map((channel) => ({ type: "channel", channel })),
      );
    });

    it("should say that the choice holds no channel yet", async () => {
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      await screen.findByText("No channels to copy yet");
    });

    it("should check again when a path was solved on the other Core", async () => {
      let isSolved = false;
      answerPlan(() => ({
        taken: isSolved ? [] : [{ path: "a.b", channels: [1], reason: "Taken" }],
      }));
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      await screen.findByText("a.b");
      isSolved = true;
      fireEvent.click(screen.getByRole("button", { name: "Check again" }));
      await waitFor(() => expect(screen.queryByText("a.b")).toBeNull());
    });

    it("should say that it cannot check while the link is down", async () => {
      const plan = answerPlan(() => ({}));
      const idle = await createIdleLink(client, uniqueName("Central"));
      const { key } = await createTask(WHOLE, idle.key);
      await renderCopy(key);
      await screen.findByText(
        `${idle.name} is not connected, so its projects and paths cannot be checked.`,
      );
      expect(plan).not.toHaveBeenCalled();
    });

    it("should say why the check failed", async () => {
      answerPlan(() => {
        throw new Error("the other Core refused");
      });
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      await screen.findByText(/the other Core refused/);
    });

    it("should check again when the check failed", async () => {
      let isBack = false;
      answerPlan(() => {
        if (!isBack) throw new Error("the other Core refused");
        return { taken: [{ path: "a.b", channels: [1], reason: "Taken" }] };
      });
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      await screen.findByText(/the other Core refused/);
      isBack = true;
      fireEvent.click(screen.getByRole("button", { name: "Check again" }));
      await screen.findByText("a.b");
      expect(screen.queryByText(/the other Core refused/)).toBeNull();
    });

    it("should say why it cannot list the projects there", async () => {
      vi.spyOn(client.links, "open").mockRejectedValue(new Error("no projects there"));
      answerPlan(() => ({ projects: [{ name: "Global" }] }));
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      await screen.findByText(/no projects there/);
    });

    it("should no longer call a project new once a start made it", async () => {
      const here = await client.projects.create({ name: uniqueName("Engine tests") });
      const there = uuid.create();
      let isMade = false;
      answerPlan(() => ({
        projects: [
          { project: here.key, name: here.name, there: isMade ? there : undefined },
        ],
      }));
      const { key } = await createTask(WHOLE);
      await renderCopy(key);
      await screen.findByText(`${here.name} (new)`);
      isMade = true;
      await report(key, TimeStamp.now(), TimeStamp.ZERO, [
        { project: here.key, there },
      ]);
      await waitFor(() => expect(screen.queryByText(`${here.name} (new)`)).toBeNull());
      // The label of the select and its value.
      expect(screen.getAllByText(here.name)).toHaveLength(2);
    });
  });

  describe("progress", () => {
    it("should show how far the copy is", async () => {
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(key, TimeStamp.now().sub(TimeSpan.minutes(5)));
      await renderCopy(key);
      expect(
        await screen.findByText("The other Core has a copy of 3 channels."),
      ).toBeTruthy();
      await waitFor(() =>
        expect(screen.getByText(/Newest value copied/).textContent).toMatch(/5 ?m/),
      );
    });

    it("should show the progress before the settings", async () => {
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(key, TimeStamp.now());
      await renderCopy(key);
      const progress = await screen.findByText("Progress");
      const data = screen.getByText("Data");
      expect(progress.compareDocumentPosition(data)).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      );
    });

    it("should give no age to a newest value of the last 30 seconds", async () => {
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(key, TimeStamp.now().sub(TimeSpan.seconds(5)));
      await renderCopy(key);
      await screen.findByText("Newest value copied less than 30s ago");
    });

    it("should give the age of a newest value above 30 seconds", async () => {
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(key, TimeStamp.now().sub(TimeSpan.seconds(31)));
      await renderCopy(key);
      const newest = await screen.findByText(/Newest value copied/);
      expect(newest.textContent).toMatch(/copied ?(3[1-9]|[4-9]\d) ?s/);
    });

    it("should name no newest value while nothing is copied from the start on", async () => {
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      const start = TimeStamp.now().sub(TimeSpan.minutes(5));
      await report(key, start, start);
      await renderCopy(key);
      await screen.findByText("The other Core has a copy of 3 channels.");
      expect(screen.queryByText(/Newest value copied/)).toBeNull();
    });

    it("should open the other Core in the browser when it is not in the list", async () => {
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(key, TimeStamp.now());
      await renderCopy(key);
      const open = await screen.findByRole("link", { name: `Open ${target.name}` });
      const { host, port } = testCoreAddress();
      expect(open.getAttribute("href")).toEqual(`http://${host}:${port}`);
    });

    it("should open the other Core here when it is in the list", async () => {
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(key, TimeStamp.now());
      const { store } = await renderCopy(key);
      const there = createCore("Central");
      const { clusterKey } = client.connection.status.details;
      act(() => {
        store.dispatch(Session.Core.set(there));
        // A saved Core learns its cluster when it connects.
        store.dispatch(Session.Core.setClusterKey({ key: there.key, clusterKey }));
      });
      fireEvent.click(
        await screen.findByRole("button", { name: `Open ${target.name}` }),
      );
      expect(Session.Core.selectSelectedKey(store.getState())).toEqual(there.key);
    });

    it("should show how far the copy is while the link is down", async () => {
      const own = await linkToItself();
      const { key } = await createTask(
        [{ every: 1, aggregation: "decimate", excluded: false }],
        own.key,
      );
      await report(key, TimeStamp.now());
      await renderCopy(key);
      const name = `Open ${own.name}`;
      await screen.findByRole("link", { name });
      const { status: up } = await client.links.retrieve({
        key: own.key,
        includeStatus: true,
      });
      assert(up != null);
      await client.statuses.set({
        ...up,
        variant: "disabled",
        message: "Shut down",
        details: { ...up.details, state: "shut_down" },
      });
      await waitFor(() => expect(screen.queryByRole("link", { name })).toBeNull());
      screen.getByText("The other Core has a copy of 3 channels.");
    });

    it("should not show how far another task was", async () => {
      const other = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(other.key, TimeStamp.now());
      await renderCopy(key);
      await screen.findByRole("tree", { name: "What to copy" });
      expect(screen.queryByText("Progress")).toBeNull();
    });

    it("should name the task that already copies to the Core, and open it", async () => {
      const first = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(first.key, TimeStamp.now());
      const { panelKey } = await renderCopy(key);
      await screen.findByText(`${first.name} already copies to ${target.name}`);
      fireEvent.click(screen.getByRole("button", { name: `Open ${first.name}` }));
      await waitFor(() =>
        expect(JSON.stringify(client.panels.watch(panelKey).getCached())).toContain(
          first.key,
        ),
      );
    });

    it("should name no other task once that one is deleted", async () => {
      const first = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(first.key, TimeStamp.now());
      await renderCopy(key);
      const message = `${first.name} already copies to ${target.name}`;
      await screen.findByText(message);
      await client.tasks.delete(first.key);
      await waitFor(() => expect(screen.queryByText(message)).toBeNull());
    });

    it("should name no other task that uses another link now", async () => {
      const own = await createIdleLink(client, uniqueName("Other"));
      const first = await createTask(
        [{ every: 1, aggregation: "decimate", excluded: false }],
        own.key,
      );
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(first.key, TimeStamp.now());
      await renderCopy(key);
      await screen.findByRole("tree", { name: "What to copy" });
      expect(screen.queryByText(/already copies to/)).toBeNull();
    });
  });

  describe("reading samples back", () => {
    const type = "read_back";

    const renderRunning = async (readBack?: TimeRange) => {
      const tsk = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(tsk.key, TimeStamp.now(), TimeStamp.ZERO, [], readBack);
      await reportTaskRunning(client, tsk);
      await renderCopy(tsk.key);
      return tsk;
    };

    it("should ask for every sample that the other Core has", async () => {
      const tsk = await renderRunning();
      const { answered } = await answerNextCommand(client, tsk, { type });
      fireEvent.click(await screen.findByRole("button", { name: "Read samples back" }));
      await screen.findByText(`Read samples back from ${target.name}?`);
      fireEvent.click(screen.getByRole("button", { name: /^Read back/ }));
      const { args } = await answered;
      expect(link.copy.readBackArgsZ.parse(args).timeRange).toEqual(
        new TimeRange(TimeStamp.ZERO, TimeStamp.MAX),
      );
    });

    it("should ask for the samples from a time on", async () => {
      const tsk = await renderRunning();
      const { answered } = await answerNextCommand(client, tsk, { type });
      fireEvent.click(await screen.findByRole("button", { name: "Read samples back" }));
      const dialog = within(await screen.findByRole("dialog"));
      const weekAgo = TimeStamp.now().sub(TimeSpan.days(7));
      fireEvent.click(dialog.getByRole("button", { name: "A time" }));
      fireEvent.click(dialog.getByRole("button", { name: /^Read back/ }));
      const { args } = await answered;
      const { timeRange } = link.copy.readBackArgsZ.parse(args);
      assert(timeRange != null);
      expect(timeRange.start.span(weekAgo).lessThan(TimeSpan.minutes(1))).toBe(true);
      expect(timeRange.end).toEqual(TimeStamp.MAX);
    });

    it("should stop reading back", async () => {
      const tsk = await renderRunning(new TimeRange(TimeStamp.ZERO, TimeStamp.MAX));
      const { answered } = await answerNextCommand(client, tsk, { type });
      fireEvent.click(await screen.findByRole("button", { name: "Stop reading back" }));
      expect(screen.queryByRole("button", { name: "Read samples back" })).toBeNull();
      const { args } = await answered;
      expect(link.copy.readBackArgsZ.parse(args).timeRange).toBeUndefined();
    });

    it("should not offer it to a person who may not edit the task", async () => {
      const tsk = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(tsk.key, TimeStamp.now());
      await reportTaskRunning(client, tsk);
      await renderTaskFormTab(CoreLink.Task.FORMS[CoreLink.Task.COPY_TYPE], {
        client,
        as: await createTaskReadOnlyClient(client, [
          link.TYPE_RESOURCE_ID,
          status.TYPE_RESOURCE_ID,
        ]),
        taskKey: tsk.key,
      });
      await screen.findByRole("link", { name: `Open ${target.name}` });
      expect(screen.queryByRole("button", { name: "Read samples back" })).toBeNull();
    });

    it("should not offer it while the task is stopped", async () => {
      const { key } = await createTask([
        { every: 1, aggregation: "decimate", excluded: false },
      ]);
      await report(key, TimeStamp.now());
      await renderCopy(key);
      await screen.findByRole("link", { name: `Open ${target.name}` });
      expect(screen.queryByRole("button", { name: "Read samples back" })).toBeNull();
    });
  });
});
