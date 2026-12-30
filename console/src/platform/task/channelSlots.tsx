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
import { deep, observe, primitive, TimeSpan } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { formPath } from "@/platform/task/types";

/** The slots of a task by their path in its form. */
type Slots = ReadonlyMap<string, task.ChannelSlot>;

const NONE: Slots = new Map();

// Edits and new channels come in groups, and each answer replaces the last one.
const SETTLE = TimeSpan.milliseconds(300);

/** The last answer of the Core. A field reads only its own slot from it. */
class Answer extends observe.Observer<Slots> {
  slots = NONE;

  set(slots: Slots): void {
    this.slots = slots;
    this.notify(slots);
  }
}

const [AnswerContext, useAnswer] = context.create<Answer>({
  displayName: "Task.ChannelSlotsContext",
  defaultValue: new Answer(),
});

const [HeldContext, useHeldContext] = context.create<ReadonlySet<channel.Key>>({
  displayName: "Task.HeldChannelsContext",
  defaultValue: new Set(),
});

/** @returns the channels that the slots hold in the config. */
const heldIn = (config: unknown, slots: Slots): ReadonlySet<channel.Key> => {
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
  const held = new Set<channel.Key>();
  slots.forEach(({ path }) => {
    const key = path.reduce<unknown>(child, { config });
    if (typeof key === "number" && key !== 0) held.add(key);
  });
  return held;
};

const useHeld = (answer: Answer): ReadonlySet<channel.Key> => {
  const { bind, get } = Form.useContext();
  const slots = useSyncExternalStore(
    (handler) => answer.onChange(handler),
    () => answer.slots,
  );
  return useSyncExternalStoreWithSelector(
    bind,
    () => get(formPath.config).value,
    (config) => heldIn(config, slots),
    deep.equal,
  );
};

export interface ChannelSlotsProviderProps extends PropsWithChildren {
  taskKey: task.Key;
}

/**
 * Reads the channel slots of the task of a form from the Core: at first, after each
 * stored edit, and after a change to a channel, which can take or free a name. While
 * the config is not ready to deploy, the last slots stay.
 */
export const ChannelSlotsProvider = ({
  taskKey,
  children,
}: ChannelSlotsProviderProps): ReactElement => {
  const client = Synnax.use();
  const [answer] = useState(() => new Answer());
  const held = useHeld(answer);
  const configHash = Form.useFieldValue(formPath.configHash);
  const folder = Form.useFieldValue(formPath.channelGroup, { optional: true });
  const newest = useRef(0);
  const refresh = useDebouncedCallback(
    (signal: AbortSignal) => {
      const read = ++newest.current;
      client?.tasks
        .retrieveChannelSlots(taskKey)
        .then((next) => {
          // Answers can come out of order, and an older one holds older names.
          if (signal.aborted || read !== newest.current || next.length === 0) return;
          answer.set(new Map(next.map((s) => [s.path.join(deep.SEPARATOR), s])));
        })
        // The slots only name what a deploy makes, and a deploy reports each failure.
        .catch((e: unknown) => {
          if (!signal.aborted) console.error("failed to read the channel slots", e);
        });
    },
    SETTLE,
    [client, taskKey, answer],
  );
  useEffect(() => {
    if (client == null) return;
    const controller = new AbortController();
    refresh(controller.signal);
    const unsubscribe = client.channels.store.subscribe((event) => {
      if (event.variant === "delete" || event.origin !== "fetch")
        refresh(controller.signal);
    });
    return () => {
      controller.abort();
      unsubscribe();
    };
  }, [client, refresh, configHash, folder]);
  return (
    <AnswerContext value={answer}>
      <HeldContext value={held}>{children}</HeldContext>
    </AnswerContext>
  );
};

/** Reads a part of the slots. Renders the caller again only when that part changes. */
const useSlots = <T,>(select: (slots: Slots) => T): T => {
  const answer = useAnswer();
  return useSyncExternalStoreWithSelector(
    (handler) => answer.onChange(handler),
    () => answer.slots,
    select,
    deep.equal,
  );
};

/**
 * @returns the channel slot at the path in the form of a task, or undefined before the
 * Core first reads the config.
 */
export const useChannelSlot = (
  path: deep.Target<channel.Key>,
): task.ChannelSlot | undefined => useSlots((slots) => slots.get(String(path)));

/**
 * @returns how many channels the next deploy of the task creates, or undefined before
 * the Core first reads the config.
 */
export const useNewChannelCount = (): number | undefined =>
  useSlots((slots) =>
    slots.size === 0
      ? undefined
      : [...slots.values()].filter(({ name }) => primitive.isNonZero(name)).length,
  );

/** @returns the channels that the slots of the task of the form hold. */
export const useHeldChannels = (): ReadonlySet<channel.Key> => useHeldContext();

const NUMBER = /^_\d+$/;

/**
 * @returns the name that the next deploy gives the new channel at the path, which adds
 * a number to a name that is taken, or the name itself while the Core has not answered.
 * An undefined name, such as one that waits for the device, stays undefined.
 */
export const usePlannedChannelName = <N extends string | undefined>(
  path: deep.Target<channel.Key>,
  name: N,
): N | string =>
  // Selects the name, not the slot, so an answer that keeps the name renders nothing.
  useSlots((slots) => {
    const planned = slots.get(String(path))?.name ?? "";
    // An answer for an earlier name says nothing about this one.
    return name != null &&
      planned.startsWith(name) &&
      NUMBER.test(planned.slice(name.length))
      ? planned
      : name;
  });
