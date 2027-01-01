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
  type project,
  type resource,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux, Synnax as PSynnax, Task } from "@synnaxlabs/pluto";
import { errors, telem, type verbs } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Channel as PlatformChannel } from "@/platform/channel";
import { type ChangeSourceParams, useChangeSource } from "@/platform/device/ChangeSource";
import type { NewEntry, PortUse } from "@/platform/device/portUse";
import { type SourceLine, sourceLinesOf } from "@/platform/device/sourceLines";
import { Modals } from "@/platform/modals";
import { Task as PlatformTask } from "@/platform/task";

/** The key of a channel that does not exist yet. */
const NEW: channel.Key = 0;

// The Core refuses a type that the entry cannot hold.
const ACCEPTS = telem.DataType.ALL.filter((t) => t.isNumeric);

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
  await PlatformChannel.retrieveChain(client, key);
  const path = PlatformChannel.folderPath(client, key, projectKey ?? undefined);
  return path == null ? "" : `${path}${PlatformChannel.SEPARATOR}`;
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

/** Returns the name and the folder of the channel that a new entry copies. */
const useExample = (tsk?: task.Task, copied?: NewEntry["copied"]): Example | null => {
  const [field] = copied == null ? [] : PlatformTask.nameFieldsOf(copied);
  const key =
    copied == null || field == null ? NEW : PlatformTask.channelIn(copied, field);
  const { data } = useStored(
    key === NEW ? null : { channel: key, project: tsk?.project ?? null },
  );
  if (copied == null || field == null) return null;
  return key === NEW
    ? PlatformChannel.splitPath(copied[field.name] ?? "")
    : (data ?? null);
};

const VERBS: verbs.Verbs = {
  present: "create",
  past: "created",
  participle: "creating",
};

interface SaveParams extends Pick<UsePortParams, "device" | "port"> {
  use: PortUse;
  /** The task that gets the entry. A new one when absent. */
  task?: task.Key;
  /** The channel of the entry, or 0 for a new one with the name. */
  channel: channel.Key;
  name: string;
  deploy: boolean;
  /** Asks before a deploy that changes what others use. A no resolves to null. */
  confirmDeploy: ReturnType<typeof PlatformTask.useConfirmDeploy>;
}

interface SaveResult {
  task: task.Task;
  deployed: boolean;
  /** Why the task did not start. */
  deployError?: unknown;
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
  return {
    ...entry,
    cmdChannelName: `${name}${COMMAND_SUFFIX}`,
    stateChannelName: `${name}${STATE_SUFFIX}`,
  };
};

const addToNewTask = async (client: Synnax, params: SaveParams): Promise<task.Task> => {
  const { use } = params;
  const initial = await use.createTask(client);
  const added = use.createEntry(initial.config);
  if (added == null) throw new Error(`no entry fits a new task of type ${use.taskType}`);
  const config = { ...(initial.config as object), channels: [fill(added.entry, params)] };
  const draft = await client.tasks.create({ ...initial, config }, undefined, {
    renameIfTaken: true,
  });
  try {
    return await client.tasks.provision(draft.key);
  } catch (e) {
    await client.tasks.delete(draft.key);
    throw errors.fromUnknown(e);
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
  return await client.tasks.provision(
    key,
    task.insert({ path: ["config", "channels"], value }),
  );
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
    try {
      await client.tasks.redeploy({ stop: [], deploy: [saved.key] }, options);
      return { task: saved, deployed: true };
    } catch (deployError) {
      return { task: saved, deployed: false, deployError };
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
  const use = uses.find(({ label }) => label === useLabel) ?? uses[0];
  const { data: tasks } = Task.useResultMultiple({ where: { devices: [device] } });
  const fitting = (tasks ?? []).filter(({ type }) => type === use.taskType);
  const target = fitting.find(({ key }) => key === taskPick) ?? fitting.at(0);
  const added = target == null ? null : use.createEntry(target.config);
  const example = useExample(target, added?.copied);
  const folders = PlatformChannel.useFolders(true, target?.project ?? undefined);
  const name = typed ?? example?.folder ?? "";
  const isNamed = PlatformChannel.splitPath(name).name !== "";
  const isOutput = added != null && PlatformTask.nameFieldsOf(added.entry).length > 1;
  const created = PlatformChannel.newFolder(folders, name);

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
  const busy = variant === "loading";
  Modals.useBusy(busy);
  const isReady = !busy && tasks != null && (picked !== NEW || isNamed);
  const handleSave = (deploy: boolean): void =>
    save({
      device,
      port,
      use,
      task: target?.key,
      channel: picked,
      name,
      deploy,
      confirmDeploy,
    });

  const lineOf = (ch: channel.Channel): SourceLine | undefined => {
    const lines = sourceLinesOf([ch]).filter((line) => line.device.type === device.type);
    return lines.length === 1 ? lines[0] : undefined;
  };
  const isLoose = ({ uses: all = [] }: channel.Channel): boolean =>
    !isOutput && all.every(({ direction }) => direction !== "write");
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

  const settings =
    example == null || example.name === "" ? "" : `, with the settings of ${example.name}`;
  return (
    <Modals.ConfirmLayout
      title="Device.Use port"
      icon={<Icon.Port />}
      message={`Use ${port} on ${deviceName}`}
      description={
        target == null
          ? "Creates a task for the channel."
          : `The channel joins ${target.name}${settings}.`
      }
      confirm={{
        label: picked === NEW ? "Create channel" : "Use channel",
        variant: busy ? "loading" : "success",
        disabled: !isReady,
      }}
      alternative={{
        label: picked === NEW ? "Create and deploy" : "Use and deploy",
        disabled: !isReady,
        onClick: () => handleSave(true),
      }}
      cancel={{ disabled: busy }}
      onConfirm={() => handleSave(false)}
      onCancel={() => close()}
    >
      {uses.length > 1 && (
        <Select.Buttons value={use.label} onChange={setUseLabel} aria-label="Type">
          {uses.map(({ label }) => (
            <Select.Item key={label} itemKey={label}>
              {label}
            </Select.Item>
          ))}
        </Select.Buttons>
      )}
      <Input.Item label="Channel">
        <PlatformTask.NewOrExistingSelect
          value={picked}
          onChange={handlePick}
          accepts={ACCEPTS}
          filter={(ch) => ch.key === picked || lineOf(ch) != null || isLoose(ch)}
          full="x"
        />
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
          <PlatformChannel.PathInput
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
          <Select.Simple
            resourceName="task"
            value={target.key}
            onChange={setTaskPick}
          >
            {fitting.map(({ key, name: taskName }) => (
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
