// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, query, type task } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Form } from "@synnaxlabs/lyra/form";
import { useSyncExternalStoreWithSelector } from "@synnaxlabs/lyra/hooks";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, primitive } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect } from "react";

import { Channel } from "@/platform/channel";
import { formPath } from "@/platform/task/types";
import { useKey } from "@/platform/task/useKey";

const [HeldContext, useHeldContext] = context.create<ReadonlySet<channel.Key>>({
  displayName: "Task.HeldChannelsContext",
  defaultValue: new Set(),
});

/** @returns a read of the values in a config by the path of a slot. */
const createReader = (config: unknown): ((path: string[]) => unknown) => {
  // A lookup by key searches the whole list, so each list is indexed once.
  const lists = new Map<unknown, Map<string, unknown>>();
  const child = (value: unknown, name: string): unknown => {
    if (!Array.isArray(value)) return deep.get(value, name);
    let entries = lists.get(value);
    if (entries == null) {
      // An entry with no key of its own is at its position, as its path has it.
      entries = new Map(
        value.map((entry: { key?: string }, i) => [entry.key ?? String(i), entry]),
      );
      lists.set(value, entries);
    }
    return entries.get(name);
  };
  return (path) => path.reduce<unknown>(child, { config });
};

const POSITION = /^\d+$/;

/**
 * @returns the message or the field of each entry that the path finds by position. An
 * edit of the list can put another entry there.
 */
const placed = (config: unknown, path: string[]): unknown[] =>
  path.flatMap((name, i) => {
    if (!POSITION.test(name)) return [];
    const at = path.slice(0, i + 1).join(deep.SEPARATOR);
    const entry = deep.get<{ message?: string; field?: string }>({ config }, at);
    return [entry?.message ?? entry?.field];
  });

/** Reads a part of the last answer of the Core. Renders only when that part changes. */
const useAnswer = <T,>(select: (answer?: task.ChannelSlots | null) => T): T => {
  const slots = Synnax.use()?.tasks.channelSlots;
  const key = useKey();
  const live = key == null ? undefined : slots?.watch(key);
  return useSyncExternalStoreWithSelector(
    (handler) => live?.onChange(handler) ?? (() => {}),
    () => live?.getCached(),
    (answer) => select(query.isLive(answer) ? answer : undefined),
    deep.equal,
  );
};

/** Reads a part of the config in the form. Renders only when that part changes. */
const useConfig = <T,>(select: (config: unknown) => T): T => {
  const { bind, get } = Form.useContext();
  return useSyncExternalStoreWithSelector(
    bind,
    () => get(formPath.config).value,
    select,
    deep.equal,
  );
};

const slotsOf = (answer?: task.ChannelSlots | null): task.ChannelSlot[] =>
  Object.values(answer?.slots ?? {});

/** @returns the channels that the slots of the task hold in the config of the form. */
const useHeld = (): ReadonlySet<channel.Key> => {
  const slots = useAnswer(slotsOf);
  return useConfig((config) => {
    const read = createReader(config);
    const keys = slots.map(({ path }) => read(path));
    return new Set(
      keys.filter((key): key is channel.Key => typeof key === "number" && key !== 0),
    );
  });
};

export interface ChannelSlotsProviderProps extends PropsWithChildren {
  taskKey: task.Key;
}

/**
 * Reads the channel slots of the task of a form as the form opens. The client keeps the
 * answer current from then on.
 */
export const ChannelSlotsProvider = ({
  taskKey,
  children,
}: ChannelSlotsProviderProps): ReactElement => {
  const client = Synnax.use();
  const held = useHeld();
  useEffect(() => {
    let isOpen = true;
    client?.tasks.channelSlots.retrieve(taskKey).catch((e: unknown) => {
      // The slots only name what a deploy makes, and a deploy reports each failure.
      if (isOpen) console.error("failed to read the channel slots", e);
    });
    return () => {
      isOpen = false;
    };
  }, [client, taskKey]);
  return <HeldContext value={held}>{children}</HeldContext>;
};

/**
 * @returns the channel slot at the path in the form of a task, or undefined before the
 * Core first reads the config.
 */
export const useChannelSlot = (
  path: deep.Target<channel.Key>,
): task.ChannelSlot | undefined => {
  const last = useAnswer((answer) => {
    const slot = answer?.slots[String(path)];
    return slot && { slot, placed: placed(answer?.config, slot.path) };
  });
  const isMoved = useConfig(
    (config) =>
      last != null && !deep.equal(placed(config, last.slot.path), last.placed),
  );
  return isMoved ? undefined : last?.slot;
};

/**
 * @returns how many channels the next deploy of the task creates, or undefined before
 * the Core first reads the config.
 */
export const useNewChannelCount = (): number | undefined => {
  const created = useAnswer((answer) => {
    if (answer == null) return undefined;
    const read = createReader(answer.config);
    return slotsOf(answer)
      .filter(({ name, dataType }) => name !== "" && dataType != null)
      .map(({ path }) => ({ path, channel: read(path) }));
  });
  return useConfig((config) => {
    // A deploy, or a pick, has put a channel where the last answer has none.
    const read = createReader(config);
    return created?.filter(({ path, channel }) => read(path) === channel).length;
  });
};

/** @returns the channels that the slots of the task of the form hold. */
export const useHeldChannels = (): ReadonlySet<channel.Key> => useHeldContext();

/**
 * @returns the name that a deploy gives the new channel at the path, or undefined while
 * nobody knows it.
 */
export const usePlannedChannelName = (
  path: deep.Target<channel.Key>,
): string | undefined => {
  const name = useChannelSlot(path)?.name;
  return primitive.isNonZero(name) ? name : undefined;
};

const NUMBER = /^_\d+$/;

/**
 * @returns the help text of a typed name that a deploy saves as another handle: text
 * that is no handle, or a name whose handle another channel has, in any case. A planned
 * name for an earlier handle says nothing about this one.
 */
export const savedHelpText = (typed: string, planned = ""): string | undefined => {
  if (typed === "" || planned === "") return undefined;
  const isOther = Channel.isHandlePath(typed)
    ? planned.toLowerCase().startsWith(typed.toLowerCase()) &&
      NUMBER.test(planned.slice(typed.length))
    : !typed.endsWith(Channel.SEPARATOR);
  return isOther ? `Saves as ${planned}` : undefined;
};
