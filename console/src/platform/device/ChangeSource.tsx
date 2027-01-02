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
  PathError,
  type resource,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Channel, Flux, Project, Task } from "@synnaxlabs/pluto";
import { errors, unique, type verbs } from "@synnaxlabs/x";
import {
  type ComponentType,
  type PropsWithChildren,
  type ReactElement,
  useState,
} from "react";

import { AddressSelect } from "@/platform/device/AddressSelect";
import { ChannelLines } from "@/platform/device/ChannelLines";
import type {
  DeviceAddress,
  SourceConfig,
  SourceConfigs,
} from "@/platform/device/sourceConfig";
import {
  describeChanges,
  nameOfLine,
  placeLines,
  type SourceLine,
  sourceLinesOf,
  swapsOf,
  wordFor,
} from "@/platform/device/sourceLines";
import { Modals } from "@/platform/modals";
import { Task as PlatformTask } from "@/platform/task";

/** A device that channels can go to. */
interface Target {
  /** Absent when a person types the address, or when no scan has found the places. */
  addresses?: DeviceAddress[];
  /** Names the channels at each address in use. */
  holders: Record<string, string>;
  /** Names the channels at each terminal in use, whichever address they use it by. */
  terminals: Record<string, string>;
  tasks: Pick<task.Payload, "key" | "name" | "type">[];
}

const retrieveTarget = async (
  client: Synnax,
  { addresses }: SourceConfig,
  id: resource.ID,
): Promise<Target> => {
  const where = { devices: [id] };
  const [channels, tasks] = await Promise.all([
    client.channels.retrieve({ where, includeUses: true }),
    client.tasks.retrieve({ where }),
  ]);
  const held = sourceLinesOf(channels).filter(({ device }) => device.key === id.key);
  const holders = Object.fromEntries(held.map((l) => [l.address, nameOfLine(l)]));
  const listed = await addresses?.retrieve(client, id.key, tasks);
  return {
    addresses: listed,
    holders,
    terminals: Object.fromEntries(
      (listed ?? [])
        .filter(({ address }) => address in holders)
        .map(({ address, terminal }) => [terminal, holders[address]]),
    ),
    tasks: tasks.map(({ key, name, type }) => ({ key, name, type })),
  };
};

/** A change of one line, as a query can hold it. */
type Change = {
  channel: channel.Key;
  address: string;
  device: string;
  from: { address: string; device: string };
  task?: task.Key;
};

/** A change that the Core refuses, and the place in the request that it names. */
interface Refusal {
  path: string[];
  message: string;
}

interface Plan {
  changes?: task.SourceChanges;
  refusal?: Refusal;
}

const { useResult: usePlan } = Flux.createRetrieve<{ changes: Change[] }, Plan>({
  name: "Source change",
  retrieve: async ({ client, query: { changes } }) => {
    try {
      const options = { swap: true, dryRun: true };
      return { changes: await client.tasks.changeSource(changes, options) };
    } catch (e) {
      const err = errors.fromUnknown(e);
      if (!PathError.matchExact(err)) throw err;
      return { refusal: { path: err.path, message: err.error.message } };
    }
  },
});

const VERBS: verbs.Verbs = {
  present: "change",
  past: "changed",
  participle: "changing",
};

interface SaveParams {
  changes: Change[];
  /** Whether the plan that the person saw swaps channels. */
  swap: boolean;
  deploy: boolean;
  /** Asks before a deploy that changes what others use. A no resolves to null. */
  confirmDeploy: ReturnType<typeof PlatformTask.useConfirmDeploy>;
}

interface SaveResult {
  changes: task.SourceChanges;
  /** Whether the running tasks restarted with the change. */
  deployed: boolean;
  /** Why the changed tasks did not restart. */
  deployError?: unknown;
}

/**
 * Leaves out the tasks that stopped while the person answered, so that the deploy does
 * not start them again. By the rule of the Core, a task deploys when it runs, or when
 * it takes a channel from a task that runs.
 */
const leaveOutStopped = async (
  client: Synnax,
  saved: task.SourceChanges,
): Promise<task.SourceChanges> => {
  const { moved, stop, deploy } = saved;
  const keys = unique.unique(moved.flatMap(({ from, to }) => [from.task, to.task]));
  const running = new Set(await PlatformTask.retrieveRunning(client, keys));
  const takesFromRunning = (key: task.Key): boolean =>
    moved.some(({ from, to }) => to.task === key && running.has(from.task));
  return {
    ...saved,
    stop: stop.filter((key) => running.has(key)),
    deploy: deploy.filter((key) => running.has(key) || takesFromRunning(key)),
  };
};

const { useUpdate: useSave } = Flux.createUpdate<SaveParams, SaveResult>({
  name: "source",
  verbs: VERBS,
  update: async ({ client, data: { changes, swap, deploy, confirmDeploy } }) => {
    let saved = await client.tasks.changeSource(changes, { swap });
    if (!deploy) return { changes: saved, deployed: false };
    let options: task.ProvisionOptions | null = {};
    // The check reads the stored configs, so it comes after the save.
    if (saved.deploy.length > 0) {
      options = await confirmDeploy(client, saved.deploy);
      if (options == null) return { changes: saved, deployed: false };
      saved = await leaveOutStopped(client, saved);
    }
    try {
      await client.tasks.redeploy(saved, options);
      return { changes: saved, deployed: true };
    } catch (deployError) {
      return { changes: saved, deployed: false, deployError };
    }
  },
});

const useReport = (word: string): ((name: string, result: SaveResult) => void) => {
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return (name, { changes: { stop, deploy, moved }, deployed, deployError }) => {
    if (deployError != null) {
      // The path of a refusal names a field of the config, which no form shows here.
      const cause = PathError.matchExact(deployError) ? deployError.error : deployError;
      handleError(cause, {
        name,
        message: `Failed to deploy the new ${word}`,
        description: `The ${word} changed. Open the task and deploy it again.`,
      });
      return;
    }
    const waiting = moved
      .flatMap(({ from, to }) => [from, to])
      .filter(({ task }) => stop.includes(task) || deploy.includes(task));
    const names = unique.unique(waiting.map(({ taskName }) => taskName));
    addStatus({
      variant: "success",
      name,
      message: `Changed ${word}`,
      description:
        deployed || names.length === 0
          ? undefined
          : `Deploy ${names.join(", ")} for the change to take effect.`,
    });
  };
};

export interface ChangeSourceParams {
  /** The lines to change, all on devices of one type. */
  lines: SourceLine[];
  /** The device that the select starts with. */
  device?: string;
  /** The terminal of the device that a single line starts with, such as "FIO4". */
  terminal?: string;
}

interface ChangeSourceValue {
  /** The resource types of the devices whose channels can change their source. */
  types: ReadonlySet<resource.Type>;
  open: (params: ChangeSourceParams) => void;
}

// Without configs, no source can change.
const [Context, useContext] = context.create<ChangeSourceValue>({
  defaultValue: { types: new Set(), open: () => {} },
  displayName: "Device.ChangeSourceContext",
});

/**
 * Returns the lines of the channels that the dialog can change, or none when their
 * devices are of several types.
 */
const useChangeableLines = (keys: channel.Key[]): SourceLine[] => {
  const { types } = useContext();
  const { data: channels = [] } = Channel.useResultMultiple({
    where: { key: { in: keys } },
    includeUses: true,
  });
  const lines = sourceLinesOf(channels).filter(({ device }) => types.has(device.type));
  return new Set(lines.map(({ device }) => device.type)).size === 1 ? lines : [];
};

/** Returns a function that opens the dialog that changes the source of channels. */
export const useChangeSource = (): ((params: ChangeSourceParams) => void) =>
  useContext().open;

/**
 * Creates the provider of the dialog that changes the source of channels, or the output
 * of commands, given the configs of all devices whose channels can change it.
 */
export const createChangeSourceProvider = (
  configs: SourceConfigs,
): ComponentType<PropsWithChildren> => {
  const configOf = (type: resource.Type): SourceConfig => {
    const config = configs[type];
    if (config == null) throw new Error(`no source config for devices of type ${type}`);
    return config;
  };

  const { useResult: useTargets } = Flux.createRetrieve<
    { devices: resource.ID[] },
    Record<string, Target>
  >({
    name: "Addresses",
    retrieve: async ({ client, query: { devices } }) => {
      const targets = await Promise.all(
        devices.map(async (id) => await retrieveTarget(client, configOf(id.type), id)),
      );
      return Object.fromEntries(devices.map(({ key }, i) => [key, targets[i]]));
    },
  });

  const ChangeSource = ({
    lines,
    device: initial,
    terminal: initialTerminal,
    close,
  }: Modals.ContentProps<ChangeSourceParams, void>): ReactElement => {
    const { type } = lines[0].device;
    const { List, label, addresses: listed } = configOf(type);
    const word = wordFor(lines);
    const [device, setDevice] = useState(initial);
    const [terminal, setTerminal] = useState(initialTerminal);
    const [picks, setPicks] = useState<Record<string, string>>({});
    const [taskPicks, setTaskPicks] = useState<Record<string, task.Key>>({});
    const report = useReport(word);
    const confirmDeploy = PlatformTask.useConfirmDeploy();
    const keys = lines.flatMap(({ channels }) => channels.map(({ key }) => key));
    const names = unique.unique(lines.map(nameOfLine));
    const name =
      names.length === 1 ? names[0] : `${unique.unique(keys).length} channels`;
    const { update: save, variant } = useSave({
      afterSuccess: ({ data }) => {
        close();
        report(name, data);
      },
    });
    const busy = variant === "loading";
    Modals.useBusy(busy);

    const homes = unique.unique(lines.map((line) => line.device.key));
    const { data: targets } = useTargets({
      devices: unique
        .unique([...homes, ...(device == null ? [] : [device])])
        .map((key) => ({ type, key })),
    });
    const { data: tasks } = Task.useResultMultiple({
      where: { key: { in: unique.unique(lines.map((line) => line.task)) } },
    });
    // Tasks in different projects share only the global devices.
    const projects = unique.unique((tasks ?? []).map(({ project }) => project));
    const shared = projects.length === 1 ? projects[0] : undefined;
    const project = tasks == null ? null : shared;
    const typeOf = ({ task }: SourceLine): string =>
      tasks?.find(({ key }) => key === task)?.type ?? "";
    const kindOf = (line: SourceLine): string =>
      listed?.kindOf({ address: line.address, taskType: typeOf(line) }) ?? "";

    const homeOf = (line: SourceLine): string => device ?? line.device.key;
    const leaving = lines.filter((line) => homeOf(line) !== line.device.key);
    const target = device == null ? undefined : targets?.[device];
    const isTyped = (at?: Target): boolean =>
      listed == null || (at != null && at.addresses == null);
    const placed =
      target?.addresses == null || tasks == null
        ? new Map(isTyped(target) ? leaving.map((l) => [l.key, l.address]) : [])
        : placeLines(
            leaving.map((line) => ({ ...line, kind: kindOf(line) })),
            target.addresses,
          );
    const atTerminal = (line: SourceLine): string | undefined =>
      targets?.[homeOf(line)]?.addresses?.find(
        (at) => at.terminal === terminal && at.kind === kindOf(line),
      )?.address;
    const addressOf = (line: SourceLine): string | undefined =>
      picks[line.key] ??
      (terminal == null ? undefined : atTerminal(line)) ??
      (homeOf(line) === line.device.key ? line.address : placed.get(line.key));

    const changed = lines.filter(
      (line) => homeOf(line) !== line.device.key || addressOf(line) !== line.address,
    );
    const changes = changed.flatMap((line): Change[] => {
      const address = addressOf(line);
      if (address == null) return [];
      return [
        {
          channel: line.channels[0].key,
          address,
          device: homeOf(line),
          from: { address: line.address, device: line.device.key },
          task: taskPicks[typeOf(line)],
        },
      ];
    });
    const picked = new Set(
      changed.flatMap(({ channels }) => channels.map(({ key }) => key)),
    );
    const complete = changed.length > 0 && changes.length === changed.length;
    const { data: plan, status } = usePlan(complete ? { changes } : null);
    const refused = plan?.refusal;
    const refusedLine = changed[Number(refused?.path[1])];
    const refusedField = refused?.path[2];

    const nameAt = ({ device: at, address }: task.Place): string | undefined =>
      targets?.[at.key]?.holders[address];
    const labelAt = ({ device: at, address }: task.Place): string =>
      targets?.[at.key]?.addresses?.find((p) => p.address === address)?.label ??
      address;
    const effects =
      plan?.changes == null
        ? []
        : describeChanges({
            changes: plan.changes,
            lines,
            picked,
            nameAt,
            labelAt,
          });
    const ready = !busy && plan?.changes != null;
    const swap = swapsOf(plan?.changes?.moved ?? [], picked).length > 0;
    const handleSave = (deploy: boolean): void =>
      save({ changes, swap, deploy, confirmDeploy });
    const restarts =
      plan?.changes != null &&
      plan.changes.stop.length + plan.changes.deploy.length > 0;

    const taskType = refusedField === "task" ? typeOf(refusedLine) : undefined;
    const askedTypes = unique.unique([
      ...Object.keys(taskPicks),
      ...(taskType == null ? [] : [taskType]),
    ]);

    return (
      <Modals.ConfirmLayout
        title={`Channel.Change ${word}`}
        icon={<Icon.Channel />}
        message={`Change ${word}${lines.length === 1 ? "" : "s"} of ${name}`}
        description="The name, data, plots, and schematics stay."
        confirm={{
          label: `Change ${word}`,
          variant: busy ? "loading" : "success",
          disabled: !ready,
        }}
        alternative={
          restarts
            ? {
                label: "Change and deploy",
                disabled: !ready,
                onClick: () => handleSave(true),
              }
            : undefined
        }
        cancel={{ disabled: busy }}
        onConfirm={() => handleSave(false)}
        onCancel={() => close()}
      >
        <Input.Item
          label="Device"
          status={refusedField === "device" ? "error" : undefined}
          helpText={refusedField === "device" ? refused?.message : undefined}
        >
          <Project.DocumentProvider value={project}>
            <List
              value={device ?? (homes.length === 1 ? homes[0] : undefined)}
              onChange={(next: string | null) => {
                if (next == null) return;
                setDevice(next);
                setTerminal(undefined);
                setPicks({});
                setTaskPicks({});
              }}
            />
          </Project.DocumentProvider>
        </Input.Item>
        <ChannelLines>
          {lines.map((line) => {
            const lineName = nameOfLine(line);
            const address = addressOf(line);
            const at = targets?.[homeOf(line)];
            const wrong =
              line === refusedLine &&
              refusedField !== "device" &&
              refusedField !== "task";
            const none = at != null && tasks != null && address == null;
            const options = (at?.addresses ?? []).filter(
              ({ kind }) => kind === kindOf(line),
            );
            const noAddress =
              options.length > 0
                ? `No free ${label.toLowerCase()}. Pick one to swap.`
                : `This device has no ${label.toLowerCase()} for this channel.`;
            const handleChange = (next?: string): void => {
              if (next != null) setPicks((prev) => ({ ...prev, [line.key]: next }));
            };
            return (
              <Input.Item
                key={line.key}
                label={lines.length === 1 ? label : lineName}
                x={lines.length > 1}
                justify="between"
                status={wrong || none ? "error" : undefined}
                helpText={wrong ? refused?.message : none ? noAddress : undefined}
              >
                {isTyped(at) ? (
                  <Input.Text
                    value={address ?? ""}
                    onChange={handleChange}
                    onlyChangeOnBlur
                    aria-label={`${label} of ${lineName}`}
                  />
                ) : (
                  <AddressSelect
                    label={label}
                    name={lineName}
                    value={address}
                    onChange={handleChange}
                    addresses={options}
                    holders={at?.holders ?? {}}
                    terminals={at?.terminals ?? {}}
                  />
                )}
              </Input.Item>
            );
          })}
        </ChannelLines>
        {askedTypes.map((asked) => (
          <Input.Item
            key={asked}
            label="Task"
            helpText={asked === taskType ? "Several tasks use this device" : undefined}
          >
            <Select.Simple
              resourceName="task"
              value={taskPicks[asked]}
              onChange={(next: task.Key) =>
                setTaskPicks((prev) => ({ ...prev, [asked]: next }))
              }
            >
              {(target?.tasks ?? [])
                .filter((t) => t.type === asked)
                .map((t) => (
                  <Select.Item key={t.key} itemKey={t.key}>
                    {t.name}
                  </Select.Item>
                ))}
            </Select.Simple>
          </Input.Item>
        ))}
        {status.variant === "error" && (
          <Text.Text status="error">{status.description ?? status.message}</Text.Text>
        )}
        {effects.length > 0 && (
          <Flex.Box y gap="tiny">
            {effects.map((effect) => (
              <Text.Text key={effect} color={9}>
                {effect}
              </Text.Text>
            ))}
          </Flex.Box>
        )}
      </Modals.ConfirmLayout>
    );
  };
  const useOpen = Modals.create<ChangeSourceParams>(ChangeSource);
  const types = new Set(Object.keys(configs) as resource.Type[]);

  const ChangeSourceProvider = ({ children }: PropsWithChildren): ReactElement => {
    const open = useOpen();
    return <Context value={{ types, open }}>{children}</Context>;
  };
  return ChangeSourceProvider;
};

interface ChangeSourceProps {
  keys: channel.Key[];
}

interface Changeable {
  /** Names what changes, such as "Change source". */
  label: string;
  open: () => void;
}

/**
 * Returns the change of the source of the channels, or of the output of commands. Null
 * when no task uses them on a device, or when the user cannot edit the tasks that do.
 */
const useChangeable = (keys: channel.Key[]): Changeable | null => {
  const lines = useChangeableLines(keys);
  const open = useChangeSource();
  const canUpdate = Access.useUpdateGranted(
    unique.unique(lines.map((line) => line.task)).map((key) => task.resourceID(key)),
  );
  if (lines.length === 0 || !canUpdate) return null;
  return { label: `Change ${wordFor(lines)}`, open: () => open({ lines }) };
};

/** Opens the dialog that changes the source of the channels, or hides without one. */
export const ChangeSourceMenuItem = ({
  keys,
}: ChangeSourceProps): ReactElement | null => {
  const changeable = useChangeable(keys);
  if (changeable == null) return null;
  return (
    <Menu.Item itemKey="changeSource" onClick={changeable.open}>
      <Icon.Hardware />
      {changeable.label}
    </Menu.Item>
  );
};

/** Opens the dialog of {@link ChangeSourceMenuItem} from the title bar of a section. */
export const ChangeSourceButton = ({
  keys,
}: ChangeSourceProps): ReactElement | null => {
  const changeable = useChangeable(keys);
  if (changeable == null) return null;
  return (
    <Button.Button
      variant="text"
      size="small"
      textColor={9}
      tooltip={changeable.label}
      tooltipLocation="left"
      onClick={changeable.open}
    >
      <Icon.Edit />
    </Button.Button>
  );
};
