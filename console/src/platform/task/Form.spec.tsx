// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, rack, type Synnax, task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import type { Status } from "@synnaxlabs/lyra/status";
import { deep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  getConfig,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { FC } from "react";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { createTestSink } from "@/platform/analytics/testutil";
import { Task } from "@/platform/task";
import {
  awaitCommand,
  clickDeploy,
  clickRedeploy,
  commitFieldInput,
  createTaskStatus,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { Session } from "@/session";
import { findIconButton, getLabeledInput, selectTestProject } from "@/testutil";

const path = deep.path<Task.Values<typeof schemas>>();

const schemas = {
  type: z.enum(["opc_read", "http_read"]),
  config: z.object({
    device: z.string().optional(),
    dataSavingDisabled: z.boolean().optional(),
    channels: z.array(z.object({ key: z.string(), disabled: z.boolean() })).default([]),
  }),
  statusData: z.object({ running: z.boolean() }).nullish(),
};

const ChildForm: FC = () => <div>child-form-body</div>;
ChildForm.displayName = "TestChildForm";

const RackProbe: FC = () => (
  <div>{`rack:${PForm.useFieldValue(path.rack, { optional: true })}`}</div>
);
RackProbe.displayName = "RackProbe";

const DeviceProbe: FC = () => (
  <div>{`device:${PForm.useFieldValue(path.config.device)}`}</div>
);
DeviceProbe.displayName = "DeviceProbe";

const DeviceField: FC = () => <PForm.Field path={path.config.device} />;
DeviceField.displayName = "DeviceField";

interface MakeRendererParams {
  showControls?: boolean;
  /** Null for a form whose channels the Core makes. */
  onConfigure?: Task.OnConfigure<(typeof schemas)["config"]> | null;
  Form?: FC;
  deployConfigZ?: z.ZodType;
}

const INITIAL_VALUES = {
  name: "New Test Task",
  type: "opc_read",
  config: { channels: [] },
};

/** @returns values that deploy: a task on a server, with no endpoint. */
const deployableOn = (device: string) => ({
  ...INITIAL_VALUES,
  type: "http_read",
  config: { channels: [], device },
});

const HTTP_SERVER = uuid.create();

const DEPLOYABLE_VALUES = deployableOn(HTTP_SERVER);

const createRenderer = ({
  showControls = true,
  onConfigure = async (_client, config) => [config, 0],
  Form = ChildForm,
  deployConfigZ = schemas.config,
}: MakeRendererParams = {}) =>
  Task.wrapForm<typeof schemas>({
    Form,
    schemas,
    deployConfigZ,
    type: "opc_read",
    onConfigure: onConfigure ?? undefined,
    showControls,
  });

const createTask = async (client: Synnax) =>
  await client.tasks.create({
    name: uniqueName("New Test Task"),
    type: "opc_read",
    config: { channels: [] },
  });

const findNameInput = (): HTMLInputElement => {
  const input = document.body.querySelector<HTMLInputElement>(
    "input[value^='New Test Task']",
  );
  if (input == null) throw new Error("name input not found");
  return input;
};

// An OPC UA read config names a typed server, so each device key also keys a server.
const DEVICES = {
  dev: uuid.create(),
  valid: uuid.create(),
  filled: uuid.create(),
  remote: uuid.create(),
};

const DeviceStatusProbe: FC = () => {
  const { status, onChange } = PForm.useField(path.config.device);
  return (
    <button
      onClick={() => onChange(DEVICES.dev)}
    >{`device-status:${status.message}`}</button>
  );
};
DeviceStatusProbe.displayName = "DeviceStatusProbe";

const createServers = async (client: Synnax, rack: rack.Key, keys: string[]) =>
  await client.opcua.servers.create(
    keys.map((key) => ({
      key,
      rack,
      name: uniqueName("server"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    })),
  );

/**
 * Creates an HTTP server on a new rack. The Core puts a task on the rack of its server.
 * @returns the rack, and the values of a task that deploys.
 */
const createHTTPServer = async (client: Synnax, key: string = uuid.create()) => {
  const rack = await client.racks.create({
    name: uniqueName("rack"),
    integrations: ["http"],
  });
  await client.http.servers.create({
    key,
    rack: rack.key,
    name: uniqueName("server"),
    address: { host: "http.example.com" },
  });
  return { rack, values: deployableOn(key) };
};

describe("wrapForm", () => {
  // The Core refuses a config that names a device it does not hold.
  beforeAll(async () => {
    const client = createTestClient();
    const rack = await client.racks.create({ name: uniqueName("rack") });
    await createServers(client, rack.key, Object.values(DEVICES));
    await createHTTPServer(client, HTTP_SERVER);
  });

  it("should produce a renderer whose displayName references the child form", () => {
    const Renderer = createRenderer();
    expect(Renderer.displayName).toContain("TestChildForm");
  });

  it("should render the header name field, the child form, and the controls", async () => {
    const client = createTestClient();
    const tsk = await createTask(client);
    const Renderer = createRenderer();
    const { container } = await renderTaskFormTab(Renderer, {
      client,
      taskKey: tsk.key,
    });
    await waitFor(() => expect(screen.getByText("child-form-body")).toBeTruthy());
    // The name input and the play button appear once the async update and command
    // grants resolve; until then the form renders in preview mode.
    await waitFor(findNameInput);
    await waitFor(() =>
      expect(container.querySelector(".lyra-icon--play")).toBeTruthy(),
    );
  });

  it("should omit the controls when showControls is false", async () => {
    const client = createTestClient();
    const tsk = await createTask(client);
    const Renderer = createRenderer({ showControls: false });
    const { container } = await renderTaskFormTab(Renderer, {
      client,
      taskKey: tsk.key,
    });
    await waitFor(() => expect(screen.getByText("child-form-body")).toBeTruthy());
    expect(container.querySelector(".lyra-icon--play")).toBeNull();
  });

  it("should keep the controls on the driver status through an edit", async () => {
    const client = createTestClient();
    const tsk = await createTask(client);
    const Renderer = createRenderer();
    await renderTaskFormTab(Renderer, { client, taskKey: tsk.key });
    const input = await waitFor(findNameInput);
    const name = uniqueName("Renamed Test Task");
    await act(async () => commitFieldInput(input, name));
    await waitFor(async () => {
      const updated = await client.tasks.retrieve({ key: tsk.key });
      expect(updated.name).toBe(name);
    });
    expect(screen.queryByText(/updating task|updated task/iu)).toBeNull();
    expect(
      screen
        .getByRole("button", { name: "Deploy and start" })
        .getAttribute("aria-disabled"),
    ).toBeNull();
  });

  it("should save an edit once its nested forms send theirs", async () => {
    const client = createTestClient();
    const tsk = await createTask(client);
    const gate = Promise.withResolvers<void>();
    const flush = vi.fn(async () => {
      await gate.promise;
      return true;
    });
    const NestedForm: FC = () => {
      Task.useFlushFirst(flush);
      return null;
    };
    await renderTaskFormTab(createRenderer({ Form: NestedForm }), {
      client,
      taskKey: tsk.key,
    });
    const input = await waitFor(findNameInput);
    const name = uniqueName("Renamed Test Task");
    await act(async () => commitFieldInput(input, name));
    await waitFor(() => expect(flush).toHaveBeenCalled());
    // The form's client caches the edit before it sends, so another client reads.
    const stored = async () => (await createTestClient().tasks.retrieve(tsk.key)).name;
    expect(await stored()).toBe(tsk.name);
    gate.resolve();
    await waitFor(async () => expect(await stored()).toBe(name));
  });

  it("should save an edit before the edits of its nested forms settle", async () => {
    const client = createTestClient();
    const tsk = await createTask(client);
    const flush = vi.fn(async () => true);
    const settled = () => new Promise<void>(() => {});
    const NestedForm: FC = () => {
      Task.useFlushFirst(flush, settled);
      return null;
    };
    await renderTaskFormTab(createRenderer({ Form: NestedForm }), {
      client,
      taskKey: tsk.key,
    });
    const input = await waitFor(findNameInput);
    const name = uniqueName("Renamed Test Task");
    await act(async () => commitFieldInput(input, name));
    // The form's client caches the edit before it sends, so another client reads.
    const other = createTestClient();
    await waitFor(async () =>
      expect((await other.tasks.retrieve(tsk.key)).name).toBe(name),
    );
    expect(flush).toHaveBeenCalled();
  });

  describe("save rule", () => {
    const ratesZ = {
      ...schemas,
      config: z.object({
        sampleRate: z.number(),
        streamRate: z.number(),
        dataSavingDisabled: z.boolean(),
      }),
    };
    const rates = deep.path<Task.Values<typeof ratesZ>>();
    const RULE_ERROR =
      "stream-rate:Stream rate must be less than or equal to the sample rate";

    const RatesProbe: FC = () => {
      const { status } = PForm.useField(rates.config.streamRate);
      const { onChange: setSampleRate } = PForm.useField(rates.config.sampleRate);
      const { onChange: setDisabled } = PForm.useField(rates.config.dataSavingDisabled);
      return (
        <>
          <span>{`stream-rate:${status.message}`}</span>
          <button onClick={() => setSampleRate(2)}>Lower sample rate</button>
          <button onClick={() => setDisabled(true)}>Disable data saving</button>
        </>
      );
    };
    RatesProbe.displayName = "RatesProbe";

    const renderRates = async (config: Record<string, unknown>) => {
      const client = createTestClient();
      const { key } = await client.tasks.create({
        name: uniqueName("New Test Task"),
        type: "opc_read",
        config,
      });
      const onConfigure = vi.fn<Task.OnConfigure<(typeof ratesZ)["config"]>>(
        async (_client, values) => [values, 0],
      );
      const Renderer = Task.wrapForm<typeof ratesZ>({
        Form: RatesProbe,
        schemas: ratesZ,
        deployConfigZ: ratesZ.config,
        saveRule: Task.READ_RATES,
        type: "opc_read",
        onConfigure,
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: key,
      });
      // The form's client caches an edit before it sends, so another client reads.
      const stored = async () => (await createTestClient().tasks.retrieve(key)).config;
      return { container, onConfigure, stored };
    };

    // The Core stores a pair that breaks the rule only under array sampling, which the
    // rule of this form does not know. So the form opens on a stored break.
    const BROKEN = {
      sampleRate: 2,
      streamRate: 25,
      sampling: { type: "array", size: 1 },
    };

    it("should show its error on the field and hold the edit", async () => {
      const { stored } = await renderRates({ sampleRate: 50, streamRate: 25 });
      await screen.findByText("stream-rate:");
      await act(async () => screen.getByText("Lower sample rate").click());
      expect(screen.getByText(RULE_ERROR)).toBeTruthy();
      expect(await stored()).toMatchObject({ sampleRate: 50, streamRate: 25 });
    });

    it("should save an edit of another field of a task that breaks it", async () => {
      const { stored } = await renderRates(BROKEN);
      await screen.findByText(RULE_ERROR);
      await act(async () => screen.getByText("Disable data saving").click());
      await waitFor(async () =>
        expect(await stored()).toMatchObject({
          sampleRate: 2,
          streamRate: 25,
          dataSavingDisabled: true,
        }),
      );
      expect(screen.getByText(RULE_ERROR)).toBeTruthy();
    });

    it("should not deploy a task that breaks it", async () => {
      const { container, onConfigure } = await renderRates(BROKEN);
      await screen.findByText(RULE_ERROR);
      await clickDeploy(container);
      await act(async () => {});
      expect(onConfigure).not.toHaveBeenCalled();
      expect(screen.getByText(RULE_ERROR)).toBeTruthy();
    });
  });

  describe("rack", () => {
    it("should load it from the retrieved task", async () => {
      const client = createTestClient();
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const tsk = await rack.createTask({
        name: uniqueName("tsk"),
        type: "opc_read",
        config: { channels: [] },
      });
      const Renderer = createRenderer({ Form: RackProbe });
      await renderTaskFormTab(Renderer, { client, taskKey: tsk.key });
      await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    });

    it("should leave the rack out for a draft task", async () => {
      const client = createTestClient();
      const tsk = await createTask(client);
      const Renderer = createRenderer({ Form: RackProbe });
      await renderTaskFormTab(Renderer, { client, taskKey: tsk.key });
      await waitFor(() => expect(screen.getByText("rack:null")).toBeTruthy());
    });
  });

  describe("deploy validation gate", () => {
    const requiredDeviceZ = schemas.config.extend({
      device: z.string({ error: "Device is required" }).min(1, "Device is required"),
    });

    const noPortZ = schemas.config.extend({
      device: z
        .string({ error: "The device has no such port" })
        .min(1, "The device has no such port"),
    });

    const PortCheckProbe: FC = () => {
      PForm.useCheck(path.config, noPortZ);
      return <DeviceStatusProbe />;
    };
    PortCheckProbe.displayName = "PortCheckProbe";

    it("should block deploy and surface field errors for an invalid config", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      let configured = false;
      const Renderer = createRenderer({
        Form: DeviceStatusProbe,
        deployConfigZ: requiredDeviceZ,
        onConfigure: async (_client, config) => {
          configured = true;
          return [config, 0];
        },
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(screen.getByText("device-status:Device is required")).toBeTruthy(),
      );
      expect(configured).toBe(false);
    });

    it("should show an error that no field shows in a toast", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const statuses: Status.NotificationSpec[] = [];
      const { container } = await renderTaskFormTab(
        createRenderer({ deployConfigZ: requiredDeviceZ }),
        {
          client,
          taskKey: draft.key,
          onStatuses: (next) => {
            statuses.length = 0;
            statuses.push(...next);
          },
        },
      );
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            message: "Failed to start task",
            description: "Device is required",
          }),
        ),
      );
    });

    it("should leave an error to the field that shows it", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const statuses: Status.NotificationSpec[] = [];
      const { container } = await renderTaskFormTab(
        createRenderer({ Form: DeviceField, deployConfigZ: requiredDeviceZ }),
        {
          client,
          taskKey: draft.key,
          onStatuses: (next) => {
            statuses.length = 0;
            statuses.push(...next);
          },
        },
      );
      await clickDeploy(container);
      expect(await screen.findByText("Device is required")).toBeTruthy();
      await act(async () => {});
      expect(statuses).not.toContainEqual(
        expect.objectContaining({ message: "Failed to start task" }),
      );
    });

    it("should put an error of a keyed list entry on the field of that entry", async () => {
      const ChannelStatus: FC = () => {
        const { status } = PForm.useField(path.config.channels.ch1.key);
        return <div>{`channel-status:${status.message}`}</div>;
      };
      ChannelStatus.displayName = "ChannelStatus";
      // The form mounts with its initial values, before the task loads.
      const ChannelStatusProbe: FC = () => {
        const channels = PForm.useFieldValue(path.config.channels);
        return channels.length > 0 ? <ChannelStatus /> : null;
      };
      ChannelStatusProbe.displayName = "ChannelStatusProbe";
      const client = createTestClient();
      const draft = await client.tasks.create(
        {
          ...INITIAL_VALUES,
          config: { device: DEVICES.dev, channels: [{ key: "ch1", disabled: false }] },
        },
        undefined,
        { renameIfTaken: true },
      );
      const Renderer = createRenderer({
        Form: ChannelStatusProbe,
        deployConfigZ: schemas.config.extend({
          channels: z.array(z.object({ key: z.string().min(4, "Key is too short") })),
        }),
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(screen.getByText("channel-status:Key is too short")).toBeTruthy(),
      );
    });

    it("should block deploy on an error from a check the form runs", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      let configured = false;
      const Renderer = createRenderer({
        Form: PortCheckProbe,
        onConfigure: async (_client, config) => {
          configured = true;
          return [config, 0];
        },
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      expect(
        screen.getByText("device-status:The device has no such port"),
      ).toBeTruthy();
      await clickDeploy(container);
      await act(async () => {});
      expect(configured).toBe(false);
    });

    it("should not show a deploy error before the first deploy", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const Renderer = createRenderer({
        Form: DeviceStatusProbe,
        deployConfigZ: requiredDeviceZ,
      });
      await renderTaskFormTab(Renderer, { client, taskKey: draft.key });
      expect(screen.getByText("device-status:")).toBeTruthy();
    });

    it("should clear a deploy error once an edit fixes it", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const Renderer = createRenderer({
        Form: DeviceStatusProbe,
        deployConfigZ: requiredDeviceZ,
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      const probe = await screen.findByText("device-status:Device is required");
      await act(async () => probe.click());
      expect(screen.getByText("device-status:")).toBeTruthy();
    });

    it("should deploy when the only issues are warnings", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      let configured = false;
      const Renderer = createRenderer({
        deployConfigZ: schemas.config.check(({ value, issues }) => {
          issues.push({
            code: "custom",
            message: "device is suspicious",
            path: ["device"],
            params: { variant: "warning" },
            input: value,
          });
        }),
        onConfigure: async (_client, config) => {
          configured = true;
          return [config, 0];
        },
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await waitFor(() => expect(configured).toBe(true));
    });

    it("should configure with the project that is open at the deploy", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const onConfigure = vi.fn<Task.OnConfigure<(typeof schemas)["config"]>>(
        async (_client, config) => [config, 0],
      );
      const Renderer = createRenderer({ deployConfigZ: z.unknown(), onConfigure });
      const { container, store } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      const openProject = await act(async () => await selectTestProject(store, client));
      await clickDeploy(container);
      await waitFor(() => expect(onConfigure).toHaveBeenCalledOnce());
      expect(onConfigure.mock.calls[0][4]).toEqual(openProject);
    });

    it("should flush a nested form before it configures", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const order: string[] = [];
      const NestedForm: FC = () => {
        Task.useFlushFirst(async () => {
          order.push("flush");
          return true;
        });
        return null;
      };
      const Renderer = createRenderer({
        Form: NestedForm,
        deployConfigZ: z.unknown(),
        onConfigure: async (_client, config) => {
          order.push("configure");
          return [config, 0];
        },
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      // Writing the configured task flushes the nested form again.
      await waitFor(() => expect(order.slice(0, 2)).toEqual(["flush", "configure"]));
    });

    it("should configure once the edits of its nested forms settle", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const gate = Promise.withResolvers<void>();
      const settled = vi.fn(async () => await gate.promise);
      const flush = async () => true;
      const NestedForm: FC = () => {
        Task.useFlushFirst(flush, settled);
        return null;
      };
      const onConfigure = vi.fn<Task.OnConfigure<(typeof schemas)["config"]>>(
        async (_client, config) => [config, 0],
      );
      const Renderer = createRenderer({
        Form: NestedForm,
        deployConfigZ: z.unknown(),
        onConfigure,
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await waitFor(() => expect(settled).toHaveBeenCalledOnce());
      await act(async () => {});
      expect(onConfigure).not.toHaveBeenCalled();
      gate.resolve();
      await waitFor(() => expect(onConfigure).toHaveBeenCalledOnce());
    });

    it("should not deploy while a nested form holds an unsent edit", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const flush = vi.fn(async () => false);
      const NestedForm: FC = () => {
        Task.useFlushFirst(flush);
        return null;
      };
      const onConfigure = vi.fn<Task.OnConfigure<(typeof schemas)["config"]>>(
        async (_client, config) => [config, 0],
      );
      const Renderer = createRenderer({
        Form: NestedForm,
        deployConfigZ: z.unknown(),
        onConfigure,
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await waitFor(() => expect(flush).toHaveBeenCalledOnce());
      await act(async () => {});
      expect(onConfigure).not.toHaveBeenCalled();
    });

    it("should not deploy while a field holds a value that fails its schema", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const DeviceForm: FC = () => {
        const { set } = PForm.useContext();
        return (
          <>
            <button onClick={() => set<unknown>(path.config.device, 5)}>invalid</button>
            <button onClick={() => set(path.config.device, DEVICES.valid)}>
              valid
            </button>
          </>
        );
      };
      DeviceForm.displayName = "DeviceForm";
      const onConfigure = vi.fn<Task.OnConfigure<(typeof schemas)["config"]>>(
        async (_client, config) => [config, 0],
      );
      const Renderer = createRenderer({
        Form: DeviceForm,
        deployConfigZ: z.unknown(),
        onConfigure,
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await act(async () => fireEvent.click(screen.getByText("invalid")));
      await clickDeploy(container);
      await act(async () => {});
      expect(onConfigure).not.toHaveBeenCalled();
      await act(async () => fireEvent.click(screen.getByText("valid")));
      await clickDeploy(container);
      await waitFor(() => expect(onConfigure).toHaveBeenCalledOnce());
      expect(onConfigure.mock.calls[0][1]).toMatchObject({ device: DEVICES.valid });
    });

    it("should keep a deploy error after an edit to another field", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const Renderer = createRenderer({
        Form: DeviceStatusProbe,
        deployConfigZ: requiredDeviceZ,
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(screen.getByText("device-status:Device is required")).toBeTruthy(),
      );
      const name = uniqueName("Renamed Test Task");
      await act(async () => commitFieldInput(findNameInput(), name));
      await waitFor(async () => {
        const updated = await client.tasks.retrieve({ key: draft.key });
        expect(updated.name).toBe(name);
      });
      expect(screen.getByText("device-status:Device is required")).toBeTruthy();
    });

    it("should keep a deploy warning after the task deploys", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(DEPLOYABLE_VALUES, undefined, {
        renameIfTaken: true,
      });
      const Renderer = createRenderer({
        Form: DeviceStatusProbe,
        deployConfigZ: schemas.config.check(({ value, issues }) => {
          issues.push({
            code: "custom",
            message: "device is suspicious",
            path: ["device"],
            params: { variant: "warning" },
            input: value,
          });
        }),
        onConfigure: async (_client, config) => [{ ...config }, 0],
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          taskKey: draft.key,
        });
        await clickDeploy(container);
        await awaitCommand(streamer, draft.key);
      } finally {
        streamer.close();
      }
      expect(screen.getByText("device-status:device is suspicious")).toBeTruthy();
    });

    it("should clear a fixed deploy error on the next deploy", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(
        {
          ...INITIAL_VALUES,
          config: { ...INITIAL_VALUES.config, device: DEVICES.valid },
        },
        undefined,
        { renameIfTaken: true },
      );
      let offline = true;
      let configured = false;
      const Renderer = createRenderer({
        Form: DeviceStatusProbe,
        deployConfigZ: schemas.config.check(({ value, issues }) => {
          if (!offline) return;
          issues.push({
            code: "custom",
            message: "Device is offline",
            path: ["device"],
            input: value,
          });
        }),
        onConfigure: async (_client, config) => {
          configured = true;
          return [config, 0];
        },
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(screen.getByText("device-status:Device is offline")).toBeTruthy(),
      );
      offline = false;
      await clickDeploy(container);
      await waitFor(() => expect(configured).toBe(true));
      expect(screen.getByText("device-status:")).toBeTruthy();
    });
  });

  describe("deploying against a live Core", () => {
    it("should persist the configured rack and issue a pinned start", async () => {
      const client = createTestClient();
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const draft = await client.tasks.create(DEPLOYABLE_VALUES, undefined, {
        renameIfTaken: true,
      });
      const Renderer = createRenderer({
        onConfigure: async (_client, config) => [config, rack.key],
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          taskKey: draft.key,
        });
        await clickDeploy(container);
        const cmd = await awaitCommand(streamer, draft.key);
        expect(cmd.type).toBe("start");
        expect(cmd.pinned).toBe(true);
        const updated = await createTestClient().tasks.retrieve({ key: draft.key });
        expect(cmd.configHash).toBe(updated.configHash);
        expect(updated.name).toBe(draft.name);
        expect(updated.rack).toBe(rack.key);
      } finally {
        streamer.close();
      }
    });

    it("should write the config fields that onConfigure fills", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const Renderer = createRenderer({
        onConfigure: async (_client, config) => [
          { ...config, device: DEVICES.filled },
          0,
        ],
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          taskKey: draft.key,
        });
        await clickDeploy(container);
        const cmd = await awaitCommand(streamer, draft.key);
        const updated = await createTestClient().tasks.retrieve({ key: draft.key });
        expect(updated.config).toMatchObject({ device: DEVICES.filled });
        expect(cmd.configHash).toBe(updated.configHash);
      } finally {
        streamer.close();
      }
    });

    it("should keep a field another client edits while onConfigure runs", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const other = createTestClient();
      await other.tasks.retrieve({ key: draft.key });
      // A wait in onConfigure can overlap the act of the deploy click and leave the act
      // environment on, so the spec waits for the form outside onConfigure.
      const shown = Promise.withResolvers<void>();
      const Renderer = createRenderer({
        Form: DeviceProbe,
        onConfigure: async (_client, config) => {
          expect(
            await other.tasks.dispatch(
              draft.key,
              task.set({ path: ["config", "device"], value: DEVICES.remote }),
            ),
          ).toBe(true);
          await shown.promise;
          return [config, 0];
        },
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          taskKey: draft.key,
        });
        await clickDeploy(container);
        await screen.findByText(`device:${DEVICES.remote}`);
        shown.resolve();
        const cmd = await awaitCommand(streamer, draft.key);
        const updated = await createTestClient().tasks.retrieve({ key: draft.key });
        expect(updated.config).toMatchObject({ device: DEVICES.remote });
        expect(cmd.configHash).toBe(updated.configHash);
      } finally {
        streamer.close();
      }
    });

    it("should report the type of the task it started", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(DEPLOYABLE_VALUES, undefined, {
        renameIfTaken: true,
      });
      const analytics = createTestSink();
      const { container } = await renderTaskFormTab(createRenderer(), {
        client,
        taskKey: draft.key,
        analytics,
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(analytics.capture).toHaveBeenCalledWith("task_started", {
          type: "opc_read",
        }),
      );
    });

    it("should start without writing for a subject who cannot update the task", async () => {
      const client = createTestClient();
      const operator = await createTestClientWithRole(client, "Operator");
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const deployed = await client.tasks.create(
        {
          ...INITIAL_VALUES,
          rack: rack.key,
        },
        undefined,
        { renameIfTaken: true },
      );
      const onConfigure = vi.fn<Task.OnConfigure<(typeof schemas)["config"]>>(
        async (_client, config) => [config, 0],
      );
      const Renderer = createRenderer({ onConfigure });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          as: operator,
          taskKey: deployed.key,
        });
        await clickDeploy(container);
        const cmd = await awaitCommand(streamer, deployed.key);
        expect(cmd.type).toBe("start");
      } finally {
        streamer.close();
      }
      expect(onConfigure).not.toHaveBeenCalled();
    });

    it("should start again after a start that got no response", async ({ signal }) => {
      // Vitest goes on to the next spec while a timed-out body keeps running, so the
      // restore registers first and the body stops before it would fake the clock.
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const client = createTestClient();
      const { rack: running, values } = await createHTTPServer(client);
      const draft = await client.tasks.create(
        { ...values, rack: running.key },
        undefined,
        { renameIfTaken: true },
      );
      // The rack reports a running Driver, so the client waits for a reply.
      const beat = async () =>
        await client.statuses.set({
          owner: rack.resourceID(running.key),
          name: "Rack Status",
          variant: "success",
          message: "Driver is running",
          time: TimeStamp.now(),
          details: { running: true },
        });
      await beat();
      // Cleanup runs even when the test times out, so a hung test leaves no fake
      // clock or heartbeat behind for the tests after it.
      const heartbeat = setInterval(() => void beat(), 1000);
      onTestFinished(() => clearInterval(heartbeat));
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const { container } = await renderTaskFormTab(createRenderer(), {
        client,
        taskKey: draft.key,
      });
      const start = await waitFor(() => {
        const b = within(container).getByRole("button", { name: "Deploy and start" });
        if (b.getAttribute("aria-disabled") === "true")
          throw new Error("start button is disabled");
        return b;
      });
      if (signal.aborted) return;
      // The command wait starts on real timers, so it still times out by itself.
      const sent = awaitCommand(streamer, draft.key);
      // Only the start's reply timer runs on the fake clock. vi.waitFor moves the
      // clock with each check, so no wait depends on how fast a busy runner ticks.
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      await act(async () => fireEvent.click(start));
      await vi.waitFor(() => screen.getByText("Sending start command"), {
        timeout: getConfig().asyncUtilTimeout,
      });
      await sent;
      await act(
        async () =>
          await vi.advanceTimersByTimeAsync(TimeSpan.seconds(10).milliseconds),
      );
      await vi.waitFor(() => screen.getByText("No response to the start command"), {
        timeout: getConfig().asyncUtilTimeout,
      });
      vi.useRealTimers();
      await clickDeploy(container);
      expect((await awaitCommand(streamer, draft.key)).type).toBe("start");
    });

    it("should deploy again after the Driver failed to configure the task", async () => {
      const client = createTestClient();
      const rack = await client.racks.create({ name: uniqueName("rack") });
      const draft = await client.tasks.create(
        { ...DEPLOYABLE_VALUES, rack: rack.key },
        undefined,
        { renameIfTaken: true },
      );
      const onConfigure = vi.fn<Task.OnConfigure<(typeof schemas)["config"]>>(
        async (_client, config) => [config, rack.key],
      );
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const { container } = await renderTaskFormTab(createRenderer({ onConfigure }), {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      const { key: cmd } = await awaitCommand(streamer, draft.key);
      await client.statuses.set(
        createTaskStatus({
          owner: task.resourceID(draft.key),
          variant: "error",
          message: "Failed to configure task",
          details: { cmd, rack: rack.key },
        }),
      );
      await screen.findByText("Failed to configure task");
      await screen.findByRole("button", { name: "Deploy and start" });
      await clickDeploy(container);
      expect((await awaitCommand(streamer, draft.key)).type).toBe("start");
      expect(onConfigure).toHaveBeenCalledTimes(2);
    });

    it("should start a task whose status fails its status data schema", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(DEPLOYABLE_VALUES, undefined, {
        renameIfTaken: true,
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        const { container } = await renderTaskFormTab(createRenderer(), {
          client,
          taskKey: draft.key,
        });
        // The status data of the task type requires running.
        await client.statuses.set(
          createTaskStatus({
            owner: task.resourceID(draft.key),
            message: "Task stopped",
            details: { data: {} },
          }),
        );
        await screen.findByText("Task stopped");
        await clickDeploy(container);
        expect((await awaitCommand(streamer, draft.key)).type).toBe("start");
      } finally {
        streamer.close();
      }
    });

    it("should not start a redeploy that a stop cancels while it configures", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      const Renderer = createRenderer({
        onConfigure: async (_client, config) => {
          await released;
          return [config, 0];
        },
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          taskKey: draft.key,
        });
        await reportTaskRunning(client, draft, "stale");
        const redeploy = await screen.findByRole("button", { name: "Redeploy" });
        await act(async () => fireEvent.click(redeploy));
        await screen.findByText("Configuring task");
        fireEvent.click(await findIconButton(container, "stop"));
        expect((await awaitCommand(streamer, draft.key)).type).toBe("stop");
        release();
        await waitFor(() => expect(screen.queryByText("Configuring task")).toBeNull());
        // A start sent after the stop would come before this second stop.
        fireEvent.click(await findIconButton(container, "stop"));
        expect((await awaitCommand(streamer, draft.key)).type).toBe("stop");
      } finally {
        streamer.close();
      }
    });

    it("should show that a start configures until its command goes out", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(DEPLOYABLE_VALUES, undefined, {
        renameIfTaken: true,
      });
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      const Renderer = createRenderer({
        onConfigure: async (_client, config) => {
          await released;
          return [config, 0];
        },
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      try {
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          taskKey: draft.key,
        });
        await clickDeploy(container);
        await screen.findByText("Configuring task");
        expect(
          within(container)
            .getByRole("button", { name: "Deploy and start" })
            .getAttribute("aria-disabled"),
        ).toBe("true");
        release();
        expect((await awaitCommand(streamer, draft.key)).type).toBe("start");
        await waitFor(() => expect(screen.queryByText("Configuring task")).toBeNull());
      } finally {
        streamer.close();
      }
    });

    describe("while the Driver starts", () => {
      const startWhileDriverStarts = async (coreMakesChannels: boolean) => {
        const client = createTestClient();
        const { rack: starting, values } = await createHTTPServer(client);
        const rackKey = starting.key;
        const setDriver = async (running: boolean) =>
          await client.statuses.set({
            owner: rack.resourceID(rackKey),
            name: "Rack Status",
            variant: running ? "success" : "loading",
            message: running ? "Driver is running" : "Driver is starting",
            time: TimeStamp.now(),
            details: { running },
          });
        await setDriver(false);
        const draft = await client.tasks.create(
          { ...values, rack: coreMakesChannels ? rackKey : undefined },
          undefined,
          { renameIfTaken: true },
        );
        const Renderer = createRenderer({
          onConfigure: coreMakesChannels
            ? null
            : async (_client, config) => [config, rackKey],
        });
        const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => streamer.close());
        const { container } = await renderTaskFormTab(Renderer, {
          client,
          taskKey: draft.key,
        });
        await clickDeploy(container);
        await screen.findByText("Waiting for the Driver to start");
        const nextCommand = async () => (await awaitCommand(streamer, draft.key)).type;
        return { container, setDriver, nextCommand };
      };

      it("should show that a start waits, and send it once the Driver runs", async () => {
        const { setDriver, nextCommand } = await startWhileDriverStarts(false);
        await setDriver(true);
        expect(await nextCommand()).toBe("start");
      });

      it.each([
        ["the Console", false],
        ["the Core", true],
      ])(
        "should drop the start on a stop and show no failure when %s makes the channels",
        async (_, coreMakesChannels) => {
          const { container, setDriver, nextCommand } =
            await startWhileDriverStarts(coreMakesChannels);
          fireEvent.click(await findIconButton(container, "stop"));
          expect(await nextCommand()).toBe("stop");
          await setDriver(true);
          await waitFor(() =>
            expect(screen.queryByText("Waiting for the Driver to start")).toBeNull(),
          );
          expect(screen.queryByText("Failed to start task")).toBeNull();
        },
      );
    });
  });

  it("should log no failed read of the channel slots once the form closes", async () => {
    const client = createTestClient();
    const { key: taskKey } = await createTask(client);
    const answer = Promise.withResolvers<task.ChannelSlots | null>();
    const read = vi.spyOn(client.tasks.channelSlots, "retrieve");
    onTestFinished(() => read.mockRestore());
    read.mockReturnValue(answer.promise);
    await renderTaskFormTab(createRenderer({ onConfigure: null }), { client, taskKey });
    await waitFor(() => expect(read).toHaveBeenCalled());
    cleanup();
    answer.reject(new Error("The client closed"));
    await expect(answer.promise).rejects.toThrow("The client closed");
  });

  describe("deploy failure", () => {
    const failConfigure = async (): Promise<never> => {
      throw new Error("The device has no port 7");
    };
    const failing = createRenderer({ onConfigure: failConfigure });

    it("should show a failed start in the footer until the task status changes", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const { container } = await renderTaskFormTab(failing, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await screen.findByText("Failed to start task");
      expect(screen.getByText("The device has no port 7")).toBeTruthy();
      await reportTaskRunning(client, draft);
      await screen.findByText("Running smoothly");
      expect(screen.queryByText("Failed to start task")).toBeNull();
    });

    it("should clear a failed start from the footer once the config it tried changes", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const Renderer = createRenderer({
        Form: DeviceStatusProbe,
        onConfigure: failConfigure,
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await screen.findByText("Failed to start task");
      await act(async () => screen.getByText("device-status:").click());
      await waitFor(async () => {
        const updated = await client.tasks.retrieve({ key: draft.key });
        expect(updated.configHash).not.toBe(draft.configHash);
      });
      await waitFor(() =>
        expect(screen.queryByText("Failed to start task")).toBeNull(),
      );
    });

    it("should keep a failed start in the footer through a rename", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const { container } = await renderTaskFormTab(failing, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await screen.findByText("Failed to start task");
      const name = uniqueName("Renamed Test Task");
      await act(async () => commitFieldInput(findNameInput(), name));
      await waitFor(async () => {
        const updated = await client.tasks.retrieve({ key: draft.key });
        expect(updated.name).toBe(name);
      });
      // The form reads the Core's echo of the rename before the footer is checked.
      await act(async () => await client.tasks.settled(draft.key));
      expect(screen.getByText("Failed to start task")).toBeTruthy();
    });

    // The footer shows a failed start, so a toast would cover the footer that shows it.
    it("should toast a failed start only while its task is not shown", async () => {
      let attempts = 0;
      const counted = createRenderer({
        onConfigure: async () => {
          attempts += 1;
          throw new Error(`The device has no port ${attempts}`);
        },
      });
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const statuses: Status.NotificationSpec[] = [];
      const { container, store, panelKey, tabKey } = await renderTaskFormTab(counted, {
        client,
        taskKey: draft.key,
        onStatuses: (next) => {
          statuses.length = 0;
          statuses.push(...next);
        },
      });
      act(() => {
        store.dispatch(
          Session.Panel.internalSelectTab({ key: panelKey, tabKey, otherTabKeys: [] }),
        );
      });
      await clickDeploy(container);
      await screen.findByText("The device has no port 1");
      act(() => {
        store.dispatch(Session.Panel.clearSelected({}));
      });
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({ description: "The device has no port 2" }),
        ),
      );
      expect(statuses).not.toContainEqual(
        expect.objectContaining({ description: "The device has no port 1" }),
      );
    });

    it("should toast a failed start when the shown check fails", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const statuses: Status.NotificationSpec[] = [];
      const { container, store } = await renderTaskFormTab(failing, {
        client,
        taskKey: draft.key,
        onStatuses: (next) => {
          statuses.length = 0;
          statuses.push(...next);
        },
      });
      // The Core does not have this panel, so the check fails.
      act(() => {
        store.dispatch(Session.Panel.select({ key: uuid.create() }));
      });
      const printError = vi.spyOn(console, "error").mockImplementation(() => {});
      await clickDeploy(container);
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({
            message: "Failed to start task",
            description: "The device has no port 7",
          }),
        ),
      );
      expect(printError).toHaveBeenCalledWith(
        `failed to check if task ${draft.key} shows`,
        expect.any(NotFoundError),
      );
      printError.mockRestore();
    });

    it("should say that a failed redeploy leaves the last deployed config running", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      const statuses: Status.NotificationSpec[] = [];
      await renderTaskFormTab(failing, {
        client,
        taskKey: draft.key,
        onStatuses: (next) => {
          statuses.length = 0;
          statuses.push(...next);
        },
      });
      await reportTaskRunning(client, draft, "stale");
      await clickRedeploy();
      await screen.findByText("Failed to deploy changes");
      expect(
        screen.getByText(
          "The task still runs its last deployed config. The device has no port 7",
        ),
      ).toBeTruthy();
      expect(statuses).toContainEqual(
        expect.objectContaining({
          name: draft.name,
          message: "Failed to deploy changes",
          description: "The device has no port 7",
        }),
      );
    });

    it("should clear a failed deploy from the footer on the next deploy", async () => {
      const client = createTestClient();
      const draft = await client.tasks.create(INITIAL_VALUES, undefined, {
        renameIfTaken: true,
      });
      let offline = false;
      const Renderer = createRenderer({
        Form: DeviceField,
        deployConfigZ: schemas.config.check(({ value, issues }) => {
          if (!offline) return;
          issues.push({
            code: "custom",
            message: "Device is offline",
            path: ["device"],
            input: value,
          });
        }),
        onConfigure: async () => {
          throw new Error("The device has no port 7");
        },
      });
      const { container } = await renderTaskFormTab(Renderer, {
        client,
        taskKey: draft.key,
      });
      await clickDeploy(container);
      await screen.findByText("Failed to start task");
      offline = true;
      await clickDeploy(container);
      await screen.findByText("Device is offline");
      await act(async () => {});
      expect(screen.queryByText("Failed to start task")).toBeNull();
    });
  });
});

describe("deploy with the form closed", () => {
  const { signal } = new AbortController();

  it("should throw the first field that fails a check of the form", async () => {
    const client = createTestClient();
    const { key } = await client.tasks.create(INITIAL_VALUES, undefined, {
      renameIfTaken: true,
    });
    const onConfigure = vi.fn<Task.OnConfigure<(typeof schemas)["config"]>>();
    const Renderer = createRenderer({
      onConfigure,
      deployConfigZ: z.object({ device: z.string("Device is required") }),
    });
    await expect(Renderer.deploy({ client, key, signal })).rejects.toMatchObject({
      path: "device",
      message: "Device is required",
    });
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should store what onConfigure fills and pin that config", async () => {
    const client = createTestClient();
    const { rack, values } = await createHTTPServer(client);
    const { key } = await client.tasks.create(values, undefined, {
      renameIfTaken: true,
    });
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    onTestFinished(() => streamer.close());
    const Renderer = createRenderer({
      onConfigure: async (_client, config) => [
        { ...config, dataSavingDisabled: true },
        rack.key,
      ],
    });
    expect(await Renderer.deploy({ client, key, signal })).toBe(true);
    const cmd = await awaitCommand(streamer, key);
    const stored = await createTestClient().tasks.retrieve({ key });
    expect(stored.rack).toBe(rack.key);
    expect(stored.config).toMatchObject({ dataSavingDisabled: true });
    expect(cmd).toMatchObject({
      type: "start",
      pinned: true,
      configHash: stored.configHash,
    });
  });

  it("should configure with the open project", async () => {
    const client = createTestClient();
    const { key } = await client.tasks.create(DEPLOYABLE_VALUES, undefined, {
      renameIfTaken: true,
    });
    const onConfigure = vi.fn<Task.OnConfigure<(typeof schemas)["config"]>>(
      async (_client, config) => [config, 0],
    );
    const openProject = uuid.create();
    await createRenderer({ onConfigure }).deploy({ client, key, signal, openProject });
    expect(onConfigure.mock.calls[0][4]).toBe(openProject);
  });

  it("should not start a task whose config changes while it configures", async () => {
    const client = createTestClient();
    const { key } = await client.tasks.create(INITIAL_VALUES, undefined, {
      renameIfTaken: true,
    });
    const Renderer = createRenderer({
      onConfigure: async (_client, config) => {
        await client.tasks.dispatch(
          key,
          task.set({
            path: ["config", "channels"],
            value: [{ key: "added", disabled: false }],
          }),
        );
        return [config, 0];
      },
    });
    await expect(Renderer.deploy({ client, key, signal })).rejects.toThrow(
      "The task changed while it deployed",
    );
  });

  it("should not start a task once its signal aborts", async () => {
    const client = createTestClient();
    const { key } = await client.tasks.create(DEPLOYABLE_VALUES, undefined, {
      renameIfTaken: true,
    });
    const controller = new AbortController();
    const Renderer = createRenderer({
      onConfigure: async (_client, config) => {
        controller.abort();
        return [config, 0];
      },
    });
    expect(await Renderer.deploy({ client, key, signal: controller.signal })).toBe(
      false,
    );
  });

  // Renders the form beside a button that deploys its task as a list does.
  const renderBesideList = async (deploy: () => Promise<void>) => {
    const client = createTestClient();
    const { values } = await createHTTPServer(client);
    const draft = await client.tasks.create(values, undefined, {
      renameIfTaken: true,
    });
    const Form = createRenderer({ Form: DeviceStatusProbe });
    const Beside: FC<Task.FormTabProps> = (props) => {
      const runDeploy = Task.useDeploy();
      const start = () =>
        void runDeploy(props.taskKey, {
          deploy,
          read: () => draft.payload,
          hint: "Open the task.",
        });
      return (
        <>
          <button onClick={start}>Start from list</button>
          <Form {...props} />
        </>
      );
    };
    const rendered = await renderTaskFormTab(Beside, { client, taskKey: draft.key });
    fireEvent.click(await screen.findByText("Start from list"));
    return { ...rendered, client, draft };
  };

  it("should show in the open form while it runs", async () => {
    const { promise: released, resolve: release } = Promise.withResolvers<void>();
    await renderBesideList(async () => await released);
    await screen.findByText("Configuring task");
    await act(async () => release());
    await waitFor(() => expect(screen.queryByText("Configuring task")).toBeNull());
  });

  it("should show its failure in the footer and on the field of the open form", async () => {
    const { container } = await renderBesideList(async () => {
      throw new Task.ConfigFieldError("device", "Device is required");
    });
    await screen.findByText("Failed to start task");
    await screen.findByText("device-status:Device is required");
    await clickDeploy(container);
    await waitFor(() => expect(screen.queryByText("Configuring task")).toBeNull());
    expect(screen.queryByText("Failed to start task")).toBeNull();
    expect(screen.queryByText("device-status:Device is required")).toBeNull();
  });
});

describe("Driver field errors", () => {
  const readSchemas = {
    type: z.literal("opc_read"),
    config: z.object({
      device: z.string(),
      sampleRate: z.number().min(1, "Must be at least 1").default(50),
      channels: z
        .array(
          z.object({
            key: z.string(),
            nodeId: z.string(),
            nodeName: z.string(),
            dataType: z.string(),
          }),
        )
        .default([]),
    }),
    statusData: Task.fieldErrorsZ.nullish(),
  };
  const readPath = deep.path<Task.Values<typeof readSchemas>>();

  const ReadForm: FC = () => (
    <>
      <PForm.NumericField path={readPath.config.sampleRate} />
      <PForm.TextField path={readPath.config.channels.second.nodeId} />
    </>
  );
  ReadForm.displayName = "ReadForm";

  const createReadRenderer = (rackKey: rack.Key = 0) =>
    Task.wrapForm<typeof readSchemas>({
      Form: ReadForm,
      schemas: readSchemas,
      deployConfigZ: readSchemas.config,
      type: "opc_read",
      onConfigure: async (_client, config) => [config, rackKey],
    });

  const RATE_ERROR = "Device would run at 1612.9 Hz";

  const createReadTask = async (client: Synnax) => {
    const { key: rack } = await client.racks.create({ name: uniqueName("rack") });
    const { key: device } = await client.opcua.servers.create({
      rack,
      name: uniqueName("server"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
    const node = { nodeName: uniqueName("node"), dataType: "float32" };
    return await client.tasks.create({
      name: uniqueName("Read Task"),
      type: "opc_read",
      config: {
        device,
        sampleRate: 10,
        channels: [
          { ...node, key: "first", nodeId: "ns=2;i=1" },
          { ...node, key: "second", nodeId: "ns=2;i=2" },
        ],
      },
    });
  };

  const setStatus = async (
    client: Synnax,
    key: task.Key,
    errors?: { path: string; message: string }[],
  ) =>
    await client.statuses.set({
      owner: task.resourceID(key),
      name: "Read Task",
      variant: errors == null ? "success" : "error",
      message: errors == null ? "Started task" : "Failed to start task",
      time: TimeStamp.now(),
      details: { running: errors == null, data: errors == null ? null : { errors } },
    });

  const renderWithRateError = async (
    client: Synnax,
    Renderer = createReadRenderer(),
  ) => {
    const tsk = await createReadTask(client);
    const rendered = await renderTaskFormTab(Renderer, { client, taskKey: tsk.key });
    await screen.findByText("Sample rate");
    await setStatus(client, tsk.key, [{ path: "sample_rate", message: RATE_ERROR }]);
    await screen.findByText(RATE_ERROR);
    return { ...rendered, tsk };
  };

  it("should show each field error of the task status on its field", async () => {
    const client = createTestClient();
    const tsk = await createReadTask(client);
    await renderTaskFormTab(createReadRenderer(), { client, taskKey: tsk.key });
    await screen.findByText("Sample rate");
    await setStatus(client, tsk.key, [
      { path: "sample_rate", message: RATE_ERROR },
      { path: "channels.1.node_id", message: "Node not found" },
    ]);
    expect(await screen.findByText(RATE_ERROR)).toBeTruthy();
    expect(screen.getByText("Node not found")).toBeTruthy();
  });

  it("should clear the field errors when a later status has none", async () => {
    const client = createTestClient();
    const { tsk } = await renderWithRateError(client);
    await setStatus(client, tsk.key);
    await waitFor(() => expect(screen.queryByText(RATE_ERROR)).toBeNull());
  });

  it("should clear a field error when the user edits its field", async () => {
    const client = createTestClient();
    await renderWithRateError(client);
    commitFieldInput(getLabeledInput("Sample rate"), "20");
    await waitFor(() => expect(screen.queryByText(RATE_ERROR)).toBeNull());
  });

  it("should keep a form error that replaced a field error at the next start", async () => {
    const client = createTestClient();
    const { container } = await renderWithRateError(client);
    commitFieldInput(getLabeledInput("Sample rate"), "0");
    await screen.findByText("Must be at least 1");
    await clickDeploy(container);
    await waitFor(() => expect(screen.getByText("Must be at least 1")).toBeTruthy());
    expect(screen.queryByText(RATE_ERROR)).toBeNull();
  });

  it("should start a task after a field error on a path the form does not hold", async () => {
    const client = createTestClient();
    const rck = await client.racks.create({ name: uniqueName("rack") });
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      const tsk = await createReadTask(client);
      const { container } = await renderTaskFormTab(createReadRenderer(rck.key), {
        client,
        taskKey: tsk.key,
      });
      await screen.findByText("Sample rate");
      await setStatus(client, tsk.key, [{ path: "", message: "Device not found" }]);
      await screen.findByText("Failed to start task");
      await clickDeploy(container);
      expect((await awaitCommand(streamer, tsk.key)).type).toBe("start");
    } finally {
      streamer.close();
    }
  });

  it("should clear the field errors and start a task whose status holds them", async () => {
    const client = createTestClient();
    const rck = await client.racks.create({ name: uniqueName("rack") });
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      const { container, tsk } = await renderWithRateError(
        client,
        createReadRenderer(rck.key),
      );
      await clickDeploy(container);
      expect((await awaitCommand(streamer, tsk.key)).type).toBe("start");
      expect(screen.queryByText(RATE_ERROR)).toBeNull();
    } finally {
      streamer.close();
    }
  });
});
