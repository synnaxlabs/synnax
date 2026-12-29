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
import { useDebouncedCallback } from "@synnaxlabs/lyra/hooks";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, primitive, TimeSpan } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

import { formPath } from "@/platform/task/types";

/** The slots of a task by their path in its form. */
type Slots = ReadonlyMap<string, task.ChannelSlot>;

const NONE: Slots = new Map();

// Edits and new channels come in groups, and each answer replaces the last one.
const SETTLE = TimeSpan.milliseconds(300);

const [Context, useContext] = context.create<Slots>({
  displayName: "Task.ChannelSlotsContext",
  defaultValue: NONE,
});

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
  const [slots, setSlots] = useState(NONE);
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
          setSlots(new Map(next.map((s) => [s.path.join(deep.SEPARATOR), s])));
        })
        // The slots only name what a deploy makes, and a deploy reports each failure.
        .catch((e: unknown) => console.error("failed to read the channel slots", e));
    },
    SETTLE,
    [client, taskKey],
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
  return <Context value={slots}>{children}</Context>;
};

/**
 * @returns the channel slot at the path in the form of a task, or undefined before the
 * Core first reads the config.
 */
export const useChannelSlot = (
  path: deep.Target<channel.Key>,
): task.ChannelSlot | undefined => useContext().get(String(path));

/**
 * @returns how many channels the next deploy of the task creates, or undefined before
 * the Core first reads the config.
 */
export const useNewChannelCount = (): number | undefined => {
  const slots = useContext();
  if (slots.size === 0) return undefined;
  return [...slots.values()].filter(({ name }) => primitive.isNonZero(name)).length;
};

/** @returns the channels that the other slots of the task of the form hold. */
export const useOtherChannels = (
  path: deep.Target<channel.Key>,
): ReadonlySet<channel.Key> => {
  const slots = useContext();
  const values = Form.useFieldValue(formPath.config);
  const own = String(path);
  const held = new Set<channel.Key>();
  slots.forEach((_, slot) => {
    if (slot === own) return;
    const key: unknown = deep.get({ config: values }, slot);
    if (typeof key === "number" && key !== 0) held.add(key);
  });
  return held;
};

const NUMBER = /^_\d+$/;

/**
 * @returns the name that the next deploy gives the new channel at the path, which adds
 * a number to a name that is taken, or the name itself while the Core has not answered.
 * An undefined name, such as one that waits for the device, stays undefined.
 */
export const usePlannedChannelName = <N extends string | undefined>(
  path: deep.Target<channel.Key>,
  name: N,
): N | string => {
  const planned = useChannelSlot(path)?.name ?? "";
  // An answer for an earlier name says nothing about this one.
  return name != null &&
    planned.startsWith(name) &&
    NUMBER.test(planned.slice(name.length))
    ? planned
    : name;
};
