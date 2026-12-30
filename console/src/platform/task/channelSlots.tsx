// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, task } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Form } from "@synnaxlabs/lyra/form";
import {
  useDebouncedCallback,
  useSyncExternalStoreWithSelector,
} from "@synnaxlabs/lyra/hooks";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, primitive, TimeSpan } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect, useRef } from "react";

import { formPath } from "@/platform/task/types";
import { useKey } from "@/platform/task/useKey";

// Edits and new channels come in groups, and each answer replaces the last one.
const SETTLE = TimeSpan.milliseconds(300);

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
const placed = (config: unknown, path: string[]): unknown[] => {
  const read = createReader(config);
  return path.flatMap((name, i) => {
    if (!POSITION.test(name)) return [];
    const entry = read(path.slice(0, i + 1)) as
      { message?: string; field?: string } | undefined;
    return [entry?.message ?? entry?.field];
  });
};

/** Reads a part of the last answer of the Core. Renders only when that part changes. */
const useAnswer = <T,>(select: (answer?: task.ChannelSlots) => T): T => {
  const table = Synnax.use()?.tasks.channelSlots;
  const key = useKey();
  return useSyncExternalStoreWithSelector(
    (handler) =>
      table == null || key == null ? () => {} : table.subscribe(handler, key),
    () => (key == null ? undefined : table?.get(key)),
    select,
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

const slotsOf = (answer?: task.ChannelSlots): task.ChannelSlot[] =>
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
 * Reads the channel slots of the task of a form from the Core: as the form opens, after
 * each stored edit, and after a change to a channel, which can take or free a name, or
 * to a record that the config names, such as a device. The last answer shows until the
 * next one.
 */
export const ChannelSlotsProvider = ({
  taskKey,
  children,
}: ChannelSlotsProviderProps): ReactElement => {
  const client = Synnax.use();
  const held = useHeld();
  const configHash = Form.useFieldValue(formPath.configHash);
  const folder = Form.useFieldValue(formPath.channelGroup, { optional: true });
  const opened = useRef<typeof client>(null);
  const read = (signal: AbortSignal): void => {
    client?.tasks
      .retrieveChannelSlots(taskKey)
      // The slots only name what a deploy makes, and a deploy reports each failure.
      .catch((e: unknown) => {
        if (!signal.aborted) console.error("failed to read the channel slots", e);
      });
  };
  const refresh = useDebouncedCallback(read, SETTLE, [client, taskKey]);
  useEffect(() => {
    if (client == null) return;
    const controller = new AbortController();
    const { signal } = controller;
    if (opened.current === client) refresh(signal);
    else read(signal);
    opened.current = client;
    const stops = [
      client.channels.store.subscribe((event) => {
        if (event.variant === "delete" || event.origin !== "fetch") refresh(signal);
      }),
      client.tasks.onConfigRecordChange(taskKey, () => refresh(signal)),
    ];
    return () => {
      controller.abort();
      stops.forEach((stop) => stop());
    };
  }, [client, taskKey, refresh, configHash, folder]);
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
 * @returns the help text of a typed name that a deploy numbers, because another channel
 * has it. A planned name for an earlier text says nothing about this one.
 */
export const numberedHelpText = (typed: string, planned = ""): string | undefined =>
  typed !== "" && planned.startsWith(typed) && NUMBER.test(planned.slice(typed.length))
    ? `Saves as ${planned}`
    : undefined;
