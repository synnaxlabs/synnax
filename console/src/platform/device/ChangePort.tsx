// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/ChangePort.css";

import {
  type channel,
  PathError,
  type resource,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Channel, Flux, Task } from "@synnaxlabs/pluto";
import { errors, unique, type verbs } from "@synnaxlabs/x";
import {
  type ComponentType,
  type PropsWithChildren,
  type ReactElement,
  useState,
} from "react";

import { CSS } from "@/platform/css";
import {
  describePortChanges,
  nameOfLine,
  placeLines,
  type PortLine,
  portLinesOf,
  swapsOf,
} from "@/platform/device/portLines";
import type { DevicePort, PortSource, PortSources } from "@/platform/device/portSource";
import { Modals } from "@/platform/modals";

/** A device that channels can go to. */
interface Target {
  /** Absent when a person types the address, or when no scan has found the ports. */
  ports?: DevicePort[];
  /** Names the channels at each address in use. */
  holders: Record<string, string>;
  /** Names the channels at each terminal in use, whichever port they use it by. */
  terminals: Record<string, string>;
  tasks: Pick<task.Payload, "key" | "name" | "type">[];
}

const retrieveTarget = async (
  client: Synnax,
  { ports }: PortSource,
  id: resource.ID,
): Promise<Target> => {
  const where = { devices: [id] };
  const [channels, tasks] = await Promise.all([
    client.channels.retrieve({ where, includeUses: true }),
    client.tasks.retrieve({ where }),
  ]);
  const held = portLinesOf(channels).filter(({ device }) => device.key === id.key);
  const holders = Object.fromEntries(held.map((l) => [l.address, nameOfLine(l)]));
  const listed = await ports?.retrieve(client, id.key, tasks);
  return {
    ports: listed,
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
  port: string;
  device: string;
  from: { port: string; device: string };
  task?: task.Key;
};

/** A change that the Core refuses, and the place in the request that it names. */
interface Refusal {
  path: string[];
  message: string;
}

interface Plan {
  changes?: task.PortChanges;
  refusal?: Refusal;
}

const { useResult: usePlan } = Flux.createRetrieve<{ changes: Change[] }, Plan>({
  name: "Port change",
  retrieve: async ({ client, query: { changes } }) => {
    try {
      const options = { swap: true, dryRun: true };
      return { changes: await client.tasks.changePort(changes, options) };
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
}

interface SaveResult {
  changes: task.PortChanges;
  /** Whether the running tasks restarted with the change. */
  deployed: boolean;
  /** Why the changed tasks did not restart. */
  deployError?: unknown;
}

const { useUpdate: useSave } = Flux.createUpdate<SaveParams, SaveResult>({
  name: "port",
  verbs: VERBS,
  update: async ({ client, data: { changes, swap, deploy } }) => {
    const saved = await client.tasks.changePort(changes, { swap });
    if (!deploy) return { changes: saved, deployed: false };
    try {
      await client.tasks.redeploy(saved);
      return { changes: saved, deployed: true };
    } catch (deployError) {
      return { changes: saved, deployed: false, deployError };
    }
  },
});

const useReport = (): ((name: string, result: SaveResult) => void) => {
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return (name, { changes: { stop, deploy, moved }, deployed, deployError }) => {
    if (deployError != null) {
      handleError(deployError, {
        name,
        message: "Failed to deploy the new port",
        description: "The port changed. Open the task and deploy it again.",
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
      message: "Changed port",
      description:
        deployed || names.length === 0
          ? undefined
          : `Deploy ${names.join(", ")} for the change to take effect.`,
    });
  };
};

export interface ChangePortParams {
  /** The ports to change, all on devices of one type. */
  lines: PortLine[];
  /** The device that the select starts with. */
  device?: string;
}

interface ChangePortValue {
  /** The resource types of the devices whose ports can change. */
  types: ReadonlySet<resource.Type>;
  open: (params: ChangePortParams) => void;
}

// Without sources, no port can change.
const [Context, useContext] = context.create<ChangePortValue>({
  defaultValue: { types: new Set(), open: () => {} },
  displayName: "Device.ChangePortContext",
});

/**
 * Returns the ports of the channels that the dialog can change, or none when their
 * devices are of several types.
 */
const useChangeablePorts = (keys: channel.Key[]): PortLine[] => {
  const { types } = useContext();
  const { data: channels = [] } = Channel.useResultMultiple({
    where: { key: { in: keys } },
    includeUses: true,
  });
  const lines = portLinesOf(channels).filter(({ device }) => types.has(device.type));
  return new Set(lines.map(({ device }) => device.type)).size === 1 ? lines : [];
};

/** Returns a function that opens the dialog that changes the ports of channels. */
export const useChangePort = (): ((params: ChangePortParams) => void) =>
  useContext().open;

interface PortSelectProps {
  name: string;
  value?: string;
  onChange: (address: string) => void;
  ports: DevicePort[];
  holders: Record<string, string>;
  terminals: Record<string, string>;
}

const PortSelect = ({
  name,
  value,
  onChange,
  ports,
  holders,
  terminals,
}: PortSelectProps): ReactElement => (
  <Select.Simple
    resourceName="port"
    value={value}
    onChange={onChange}
    triggerProps={{
      "aria-label": `Port of ${name}`,
      className: CSS.BE("change-port", "port"),
    }}
  >
    {ports.map(({ address, terminal, label = address, connector }) => (
      <Select.Item
        key={address}
        itemKey={address}
        label={label}
        justify="between"
        gap="large"
      >
        <Flex.Box x gap="small">
          {label}
          {terminal !== address && <Text.Text color={9}>{terminal}</Text.Text>}
        </Flex.Box>
        <Text.Text color={9} overflow="fade">
          {holders[address] ?? terminals[terminal] ?? connector}
        </Text.Text>
      </Select.Item>
    ))}
  </Select.Simple>
);

/**
 * Creates the provider of the dialog that changes the ports of channels, given the
 * sources of all devices whose ports can change.
 */
export const createChangePortProvider = (
  sources: PortSources,
): ComponentType<PropsWithChildren> => {
  const sourceOf = (type: resource.Type): PortSource => {
    const source = sources[type];
    if (source == null) throw new Error(`no ports for devices of type ${type}`);
    return source;
  };

  const { useResult: useTargets } = Flux.createRetrieve<
    { devices: resource.ID[] },
    Record<string, Target>
  >({
    name: "Ports",
    retrieve: async ({ client, query: { devices } }) => {
      const targets = await Promise.all(
        devices.map(async (id) => await retrieveTarget(client, sourceOf(id.type), id)),
      );
      return Object.fromEntries(devices.map(({ key }, i) => [key, targets[i]]));
    },
  });

  const ChangePort = ({
    lines,
    device: initial,
    close,
  }: Modals.ContentProps<ChangePortParams, void>): ReactElement => {
    const { type } = lines[0].device;
    const { List, ports: listed } = sourceOf(type);
    const [device, setDevice] = useState(initial);
    const [picks, setPicks] = useState<Record<string, string>>({});
    const [taskPicks, setTaskPicks] = useState<Record<string, task.Key>>({});
    const report = useReport();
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
    const typeOf = ({ task }: PortLine): string =>
      tasks?.find(({ key }) => key === task)?.type ?? "";
    const kindOf = (line: PortLine): string =>
      listed?.kindOf({ address: line.address, taskType: typeOf(line) }) ?? "";

    const homeOf = (line: PortLine): string => device ?? line.device.key;
    const leaving = lines.filter((line) => homeOf(line) !== line.device.key);
    const target = device == null ? undefined : targets?.[device];
    const isTyped = (at?: Target): boolean =>
      listed == null || (at != null && at.ports == null);
    const placed =
      target?.ports == null || tasks == null
        ? new Map(isTyped(target) ? leaving.map((l) => [l.key, l.address]) : [])
        : placeLines(
            leaving.map((line) => ({ ...line, kind: kindOf(line) })),
            target.ports,
          );
    const addressOf = (line: PortLine): string | undefined =>
      picks[line.key] ??
      (homeOf(line) === line.device.key ? line.address : placed.get(line.key));

    const changed = lines.filter(
      (line) => homeOf(line) !== line.device.key || addressOf(line) !== line.address,
    );
    const changes = changed.flatMap((line): Change[] => {
      const port = addressOf(line);
      if (port == null) return [];
      return [
        {
          channel: line.channels[0].key,
          port,
          device: homeOf(line),
          from: { port: line.address, device: line.device.key },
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

    const nameAt = ({ device: at, address }: task.Port): string | undefined =>
      targets?.[at.key]?.holders[address];
    const labelAt = ({ device: at, address }: task.Port): string =>
      targets?.[at.key]?.ports?.find((p) => p.address === address)?.label ?? address;
    const effects =
      plan?.changes == null
        ? []
        : describePortChanges({
            changes: plan.changes,
            lines,
            picked,
            nameAt,
            labelAt,
            tared: new Set(tasks?.flatMap(({ tares }) => tares.map((t) => t.channel))),
          });
    const ready = !busy && plan?.changes != null;
    const swap = swapsOf(plan?.changes?.moved ?? [], picked).length > 0;
    const handleSave = (deploy: boolean): void => save({ changes, swap, deploy });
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
        title="Channel.Change port"
        icon={<Icon.Channel />}
        message={`Change ${lines.length === 1 ? "port" : "ports"} of ${name}`}
        description="The name, data, plots, and schematics stay."
        confirm={{
          label: "Change port",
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
          <List
            value={device ?? (homes.length === 1 ? homes[0] : undefined)}
            onChange={(next: string | null) => {
              if (next == null) return;
              setDevice(next);
              setPicks({});
              setTaskPicks({});
            }}
          />
        </Input.Item>
        <Flex.Box y className={CSS.BE("change-port", "lines")}>
          {lines.map((line) => {
            const lineName = nameOfLine(line);
            const address = addressOf(line);
            const at = targets?.[homeOf(line)];
            const wrong =
              line === refusedLine &&
              refusedField !== "device" &&
              refusedField !== "task";
            const none = at != null && tasks != null && address == null;
            const options = (at?.ports ?? []).filter(
              ({ kind }) => kind === kindOf(line),
            );
            const noPort =
              options.length > 0
                ? "No free port. Pick one to swap."
                : "This device has no port for this channel.";
            const handleChange = (next: string): void =>
              setPicks((prev) => ({ ...prev, [line.key]: next }));
            return (
              <Input.Item
                key={line.key}
                label={lines.length === 1 ? "Port" : lineName}
                x={lines.length > 1}
                justify="between"
                status={wrong || none ? "error" : undefined}
                helpText={wrong ? refused?.message : none ? noPort : undefined}
              >
                {isTyped(at) ? (
                  <Input.Text
                    value={address ?? ""}
                    onChange={handleChange}
                    onlyChangeOnBlur
                    aria-label={`Port of ${lineName}`}
                  />
                ) : (
                  <PortSelect
                    name={lineName}
                    value={address}
                    onChange={handleChange}
                    ports={options}
                    holders={at?.holders ?? {}}
                    terminals={at?.terminals ?? {}}
                  />
                )}
              </Input.Item>
            );
          })}
        </Flex.Box>
        {askedTypes.map((asked) => (
          <Input.Item
            key={asked}
            label="Task"
            helpText={asked === taskType ? "Several tasks use this device." : undefined}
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
  const useOpen = Modals.create<ChangePortParams>(ChangePort);
  const types = new Set(Object.keys(sources) as resource.Type[]);

  const ChangePortProvider = ({ children }: PropsWithChildren): ReactElement => {
    const open = useOpen();
    return <Context value={{ types, open }}>{children}</Context>;
  };
  return ChangePortProvider;
};

export interface ChangePortMenuItemProps {
  keys: channel.Key[];
}

/** Opens the dialog that changes the ports of the channels. Hidden without ports. */
export const ChangePortMenuItem = ({
  keys,
}: ChangePortMenuItemProps): ReactElement | null => {
  const lines = useChangeablePorts(keys);
  const open = useChangePort();
  const canUpdate = Access.useUpdateGranted(
    unique.unique(lines.map((line) => line.task)).map((key) => task.resourceID(key)),
  );
  if (lines.length === 0 || !canUpdate) return null;
  return (
    <Menu.Item itemKey="changePort" onClick={() => open({ lines })}>
      <Icon.Hardware />
      Change port
    </Menu.Item>
  );
};
