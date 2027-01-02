// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DisconnectedError,
  type group,
  PathError,
  type project,
  type resource,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Flux, Project, Synnax as PSynnax, Task } from "@synnaxlabs/pluto";
import { DataType, errors, type verbs } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Channel } from "@/platform/channel";
import {
  type ChangeSourceParams,
  useChangeSource,
} from "@/platform/device/ChangeSource";
import type { PortUse } from "@/platform/device/portUse";
import { type SourceLine, sourceLinesOf } from "@/platform/device/sourceLines";
import { Modals } from "@/platform/modals";
import { Task as PlatformTask } from "@/platform/task";
import { Session } from "@/session";

/** The key of a channel that does not exist yet. */
const NEW: channel.Key = 0;

// The Core refuses a type that the entry cannot hold.
const ACCEPTS = DataType.ALL.filter((t) => t.isNumeric);

export interface UsePortParams {
  device: resource.ID;
  deviceName: string;
  /** The name on the terminal of the port, such as "FIO4". */
  port: string;
  /** The ways that a task can use the port. Never empty. */
  uses: PortUse[];
}

interface ContentParams extends UsePortParams {
  /** Opens the dialog that moves a channel here from the port that it has now. */
  move: (params: ChangeSourceParams) => void;
}

/** What an entry of a task says about the channel that it holds. */
interface Example {
  name: string;
  /** The folder of the channel with its separator, or "" at the top. */
  folder: string;
}

const retrieveFolder = async (
  client: Synnax,
  key: group.Key | undefined,
  projectKey: project.Key | null,
): Promise<string> => {
  if (key == null) return "";
  await Channel.retrieveChain(client, key);
  const path = Channel.folderPath(client, key, projectKey ?? undefined);
  return path == null ? "" : `${path}${Channel.SEPARATOR}`;
};

const { useResult: useStored } = Flux.createRetrieve<
  { channel: channel.Key; project: project.Key | null },
  Example
>({
  name: "Channel",
  retrieve: async ({ client, query }) => {
    const { name, group } = await client.channels.retrieve(query.channel);
    return { name, folder: await retrieveFolder(client, group, query.project) };
  },
});

/** Returns the name and the folder of the first channel of an entry. */
const useExample = (
  projectKey: project.Key | null,
  entry?: PlatformTask.NamedEntry,
): Example | null => {
  const field = entry == null ? undefined : PlatformTask.nameFieldsOf(entry).at(0);
  const key =
    entry == null || field == null ? NEW : PlatformTask.channelIn(entry, field);
  const { data } = useStored(
    key === NEW ? null : { channel: key, project: projectKey },
  );
  if (entry == null || field == null) return null;
  return key === NEW ? Channel.splitPath(entry[field.name] ?? "") : (data ?? null);
};

const VERBS: verbs.Verbs = {
  present: "create",
  past: "created",
  participle: "creating",
};

interface SaveParams {
  use: PortUse;
  /** The task that gets the entry. A new one when absent. */
  task?: task.Key;
  /** The project of a new task. */
  project?: project.Key;
  /** The channel of the entry, or 0 for a new one with the name. */
  channel: channel.Key;
  name: string;
  deploy: boolean;
  /** Whether the task ran when the person chose to deploy. */
  running: boolean;
  /** Asks before a deploy that changes what others use. A no resolves to null. */
  confirmDeploy: ReturnType<typeof PlatformTask.useConfirmDeploy>;
}

interface SaveResult {
  task: task.Task;
  deployed: boolean;
  /** Why the task did not start. */
  deployError?: Error;
}

// The Core ends its own names for the channels of an output the same way.
const COMMAND_SUFFIX = "_cmd";
const STATE_SUFFIX = "_state";

/** Adds the channel, or the names of the new ones, to an entry. */
const fill = (
  entry: PlatformTask.NamedEntry,
  { channel, name }: Pick<SaveParams, "channel" | "name">,
): PlatformTask.NamedEntry => {
  const fields = PlatformTask.nameFieldsOf(entry);
  if (channel !== NEW) return { ...entry, [fields[0].channel]: channel };
  if (fields.length === 1) return { ...entry, [fields[0].name]: name };
  const [command, state] = fields;
  return {
    ...entry,
    [command.name]: `${name}${COMMAND_SUFFIX}`,
    [state.name]: `${name}${STATE_SUFFIX}`,
  };
};

/** Drops the field of the config that a refusal names, which no form shows here. */
const reasonOf = (error: unknown): Error =>
  PathError.matchExact(error) ? error.error : errors.fromUnknown(error);

const addToNewTask = async (client: Synnax, params: SaveParams): Promise<task.Task> => {
  const { use } = params;
  const initial = await use.createTask(client);
  const added = use.createEntry(initial.config);
  if (added == null)
    throw new Error(`no entry fits a new task of type ${use.taskType}`);
  const config = {
    ...(initial.config as object),
    channels: [fill(added.entry, params)],
  };
  const draft = await client.tasks.create(
    { ...initial, project: params.project, config },
    undefined,
    { renameIfTaken: true },
  );
  try {
    return await client.tasks.provision(draft.key);
  } catch (e) {
    // The person needs the reason of the refusal, also when the cleanup fails.
    await client.tasks.delete(draft.key).catch(console.error);
    throw reasonOf(e);
  }
};

const addToTask = async (
  client: Synnax,
  key: task.Key,
  params: SaveParams,
): Promise<task.Task> => {
  const { config, name } = await client.tasks.retrieve(key);
  const added = params.use.createEntry(config);
  if (added == null) throw new Error(`The config of ${name} is not valid`);
  const value = fill(added.entry, params);
  const after = added.channels.at(-1)?.key;
  try {
    return await client.tasks.provision(
      key,
      task.insert({ path: ["config", "channels"], value, after }),
    );
  } catch (e) {
    throw reasonOf(e);
  }
};

const { useUpdate: useSave } = Flux.createUpdate<SaveParams, SaveResult>({
  name: "channel",
  verbs: VERBS,
  update: async ({ client, data }) => {
    const saved =
      data.task == null
        ? await addToNewTask(client, data)
        : await addToTask(client, data.task, data);
    if (!data.deploy) return { task: saved, deployed: false };
    const options = await data.confirmDeploy(client, [saved.key]);
    if (options == null) return { task: saved, deployed: false };
    if (data.running) {
      // A deploy of a task that stopped in the meantime starts it again.
      const running = await PlatformTask.retrieveRunning(client, [saved.key]);
      if (running.length === 0) return { task: saved, deployed: false };
    }
    try {
      await client.tasks.redeploy({ stop: [], deploy: [saved.key] }, options);
      return { task: saved, deployed: true };
    } catch (e) {
      return { task: saved, deployed: false, deployError: reasonOf(e) };
    }
  },
});

const UsePort = ({
  device,
  deviceName,
  port,
  uses,
  move,
  close,
}: Modals.ContentProps<ContentParams, void>): ReactElement => {
  const [useLabel, setUseLabel] = useState(uses[0].label);
  const [picked, setPicked] = useState<channel.Key>(NEW);
  const [typed, setTyped] = useState<string>();
  const [taskPick, setTaskPick] = useState<task.Key>();
  const client = PSynnax.use();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const confirmDeploy = PlatformTask.useConfirmDeploy();
  const kind = uses.find(({ label }) => label === useLabel) ?? uses[0];
  const openProject = Session.Project.useSelectOptionalSelected();
  const { data: tasks } = Task.useResultMultiple({ where: { devices: [device] } });
  const { data: peers = [] } = Task.useResultMultiple({
    where: { type: { eq: kind.taskType } },
  });
  // A task of another project does not show in the open one.
  const isShown = ({ project }: task.Task): boolean =>
    project == null || project === openProject;
  const movable = new Set(
    peers.filter(isShown).flatMap(({ config }) => kind.channelsOf(config)),
  );
  const fitting = (tasks ?? [])
    .filter((tsk) => tsk.type === kind.taskType && isShown(tsk))
    .flatMap((tsk) => {
      const added = kind.createEntry(tsk.config);
      return added == null ? [] : [{ task: tsk, added }];
    })
    // A channel joins the most channels of its kind, whose settings it can copy.
    .toSorted((a, b) => b.added.count - a.added.count);
  const { task: target, added } =
    fitting.find((fit) => fit.task.key === taskPick) ?? fitting.at(0) ?? {};
  const home = (target == null ? openProject : target.project) ?? null;
  const neighbor = useExample(home, added?.neighbor);
  const last = useExample(home, added?.channels.at(-1));
  const folders = Channel.useFolders(true, home ?? undefined);
  const name = typed ?? (neighbor ?? last)?.folder ?? "";
  const isNamed = Channel.splitPath(name).name !== "";
  const isOutput = kind.output;
  const created = Channel.newFolder(folders, name);

  const { update: save, variant } = useSave({
    afterSuccess: ({ data: { task: saved, deployed, deployError } }) => {
      close();
      if (deployError != null) {
        handleError(deployError, {
          name: saved.name,
          message: "Failed to deploy changes",
          description: `The task has the channel on ${port}. Open the task and deploy it again.`,
        });
        return;
      }
      addStatus({
        variant: "success",
        name: saved.name,
        message: `Added channel on ${port}`,
        description: deployed
          ? undefined
          : `Deploy ${saved.name} for the change to take effect.`,
      });
    },
  });
  const isRunning = target?.status?.details.running === true;
  const busy = variant === "loading";
  Modals.useBusy(busy);
  const isReady = !busy && tasks != null && (picked !== NEW || isNamed);
  const handleSave = (deploy: boolean): void =>
    save({
      use: kind,
      task: target?.key,
      project: openProject,
      channel: picked,
      name,
      deploy,
      running: isRunning,
      confirmDeploy,
    });

  const lineOf = (ch: channel.Channel): SourceLine | undefined => {
    const lines = sourceLinesOf([ch]).filter(
      (line) => line.device.type === device.type && line.output === isOutput,
    );
    return lines.length === 1 ? lines[0] : undefined;
  };
  // A channel that the task can use, with no source, that no task sends to a device.
  const isLoose = ({ project, uses: all = [] }: channel.Channel): boolean =>
    !isOutput &&
    (project == null || project === home) &&
    all.every(
      ({ direction, points }) =>
        direction !== "write" && points.every((point) => point.device == null),
    );
  const canPick = (ch: channel.Channel): boolean =>
    ch.key === picked || isLoose(ch) || (movable.has(ch.key) && lineOf(ch) != null);
  const handlePick = (next: channel.Key): void =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const [ch] = await client.channels.retrieve({
        where: { key: { in: [next] } },
        includeUses: true,
      });
      const line = ch == null ? undefined : lineOf(ch);
      if (line == null) {
        setPicked(next);
        return;
      }
      close();
      move({ lines: [line], device: device.key, terminal: port });
    }, "Failed to pick channel");

  const handleUseChange = (label: string): void => {
    setUseLabel(label);
    // An output takes no channel without a source.
    if (uses.some((use) => use.label === label && use.output)) setPicked(NEW);
  };

  const settings =
    kind.copies && neighbor != null && neighbor.name !== ""
      ? `, with the settings of ${neighbor.name}`
      : "";
  // The tree and the task name a port by its address, and the device by its terminal.
  const portName = port === kind.address ? port : `${port} (${kind.address})`;
  const verb = picked === NEW ? "Create" : "Use";
  const saveLabel = `${verb} ${picked === NEW && isOutput ? "channels" : "channel"}`;
  const deployLabel = `${verb} and deploy`;
  // A running task uses the channel only after a deploy. A deploy of any other task
  // starts hardware, which takes a click and never the key of the main button.
  const deploys = tasks == null || isRunning;
  return (
    <Modals.ConfirmLayout
      title="Device.Use port"
      icon={<Icon.Port />}
      message={`Use ${portName} on ${deviceName}`}
      description={
        target == null
          ? "Creates a task for the channel."
          : `The channel joins ${target.name}${settings}.`
      }
      confirm={{
        label: deploys ? deployLabel : saveLabel,
        variant: busy ? "loading" : "success",
        disabled: !isReady,
      }}
      alternative={{
        label: deploys ? saveLabel : deployLabel,
        disabled: !isReady,
        onClick: () => handleSave(!deploys),
      }}
      cancel={{ disabled: busy }}
      onConfirm={() => handleSave(deploys)}
      onCancel={() => close()}
    >
      {uses.length > 1 && (
        <Select.Buttons value={kind.label} onChange={handleUseChange} aria-label="Type">
          {uses.map(({ label }) => (
            <Select.Item key={label} itemKey={label}>
              {label}
            </Select.Item>
          ))}
        </Select.Buttons>
      )}
      <Input.Item label="Channel">
        <Project.DocumentProvider value={home ?? undefined}>
          <PlatformTask.NewOrExistingChannelSelect
            value={picked}
            onChange={handlePick}
            accepts={ACCEPTS}
            filter={canPick}
            full="x"
          />
        </Project.DocumentProvider>
      </Input.Item>
      {picked === NEW && (
        <Input.Item
          label="Name"
          helpText={
            created != null
              ? `Creates folder ${created}`
              : isOutput && isNamed
                ? `Creates ${name}${COMMAND_SUFFIX} and ${name}${STATE_SUFFIX}`
                : undefined
          }
        >
          <Channel.PathInput
            autoFocus
            value={name}
            onChange={setTyped}
            folders={folders}
            aria-label="Channel name"
          />
        </Input.Item>
      )}
      {fitting.length > 1 && target != null && (
        <Input.Item label="Task">
          <Select.Simple resourceName="task" value={target.key} onChange={setTaskPick}>
            {fitting.map(({ task: { key, name: taskName } }) => (
              <Select.Item key={key} itemKey={key}>
                {taskName}
              </Select.Item>
            ))}
          </Select.Simple>
        </Input.Item>
      )}
    </Modals.ConfirmLayout>
  );
};

const useOpen = Modals.create<ContentParams>(UsePort);

/** Returns a function that opens the dialog that puts a channel on a free port. */
export const useUsePort = (): ((params: UsePortParams) => void) => {
  const open = useOpen();
  const move = useChangeSource();
  return (params) => open({ ...params, move });
};
