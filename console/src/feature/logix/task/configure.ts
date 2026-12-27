// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, logix, type rack, type Synnax } from "@synnaxlabs/client";
import { map, primitive } from "@synnaxlabs/x";

import type { Side } from "@/feature/logix/task/side";
import { type Channel, tagKey } from "@/feature/logix/task/types";
import { Task } from "@/platform/task";

export interface Plan {
  /** The channel that each enabled task channel keeps, by key. */
  channels: Map<string, channel.Key>;
  /** The name of the channel that deploying creates for each other one, by key. */
  creates: Map<string, string>;
}

const PROGRAM_PREFIX = /^Program:/i;

/**
 * @returns the name that a new channel of the tag takes when it is free. A tag of a
 * program starts with the name of the program.
 */
export const newChannelName = <C extends Channel>(tag: string, side: Side<C>): string =>
  `${channel.escapeInvalidName(tag.replace(PROGRAM_PREFIX, ""))}${side.suffix}`;

/**
 * @returns the Synnax channel of a task channel, or 0 when the controller does not bind
 * it to the tag. A deploy then gives the task channel another one.
 */
export const getBoundChannel = <C extends Channel>(
  controller: logix.controller.Controller,
  c: C,
  side: Side<C>,
): channel.Key => {
  const own = side.get(c);
  const tag = tagKey(c.tag);
  const isBound = controller[side.bindings].some(
    (b) => b.channel === own && tagKey(b.tag) === tag,
  );
  return isBound ? own : 0;
};

/**
 * Plans the channel of each enabled task channel that names a tag. It keeps its own
 * channel while the controller binds it to the tag, else it takes a stored channel that
 * the controller binds to the tag, else deploying creates one. It never takes a channel
 * that another task channel holds, or one whose data type no tag has.
 */
export const planChannels = <C extends Channel>(
  planner: Task.Planner,
  controller: logix.controller.Controller,
  channels: C[],
  side: Side<C>,
): Plan => {
  const boundTo = new Map<string, channel.Key[]>();
  for (const { tag, channel } of controller[side.bindings])
    map.getOrInsert(boundTo, tagKey(tag), () => []).push(channel);
  const planned = channels
    .filter(({ disabled, tag }) => !disabled && tag !== "")
    .map((c) => {
      const own = side.get(c);
      const bound = boundTo.get(tagKey(c.tag)) ?? [];
      return {
        task: c,
        name: newChannelName(c.tag, side),
        own: [own]
          .filter((key) => bound.includes(key))
          .map(planner.retrieve)
          .filter((ch) => ch != null),
        others: bound
          .filter((key) => key !== own)
          .map(planner.retrieveVisible)
          .filter((ch) => ch != null)
          .filter(
            ({ virtual, dataType }) =>
              !virtual && logix.dataTypeZ.safeParse(dataType.toString()).success,
          ),
      };
    });
  planner.readNames(
    planned.filter(({ task }) => task.name === "").map(({ name }) => name),
  );
  const plan: Plan = { channels: new Map(), creates: new Map() };
  const taken = new Set(channels.filter(({ disabled }) => disabled).map(side.get));
  const keep = (c: C, candidates: channel.Channel[]) => {
    const kept = candidates.find(({ key }) => !taken.has(key));
    if (kept == null || plan.channels.has(c.key)) return;
    plan.channels.set(c.key, kept.key);
    taken.add(kept.key);
  };
  planned.forEach(({ task, own }) => keep(task, own));
  planned.forEach(({ task, others }) => keep(task, others));
  for (const { task, name } of planned)
    if (!plan.channels.has(task.key))
      plan.creates.set(
        task.key,
        primitive.isNonZero(task.name) ? task.name : planner.claim(name),
      );
  return plan;
};

interface Binding {
  tag: string;
  channel: channel.Key;
}

/**
 * Binds each channel to its tag on the controller. A binding replaces the binding of
 * the same channel, and a write also replaces the write of its tag. The reads of other
 * channels stay, as other tasks can read the same tag.
 * @throws {ValidationError} if another deploy bound the tag of a write meanwhile.
 */
const bind = async (
  client: Synnax,
  controller: logix.controller.Controller,
  list: Side<Channel>["bindings"],
  wanted: Binding[],
): Promise<void> => {
  const edits: logix.controller.Action[] = [];
  let bindings: Binding[] = controller[list];
  for (const { tag, channel } of wanted) {
    if (bindings.some((b) => b.channel === channel && b.tag === tag)) continue;
    const replaced = bindings.filter(
      (b) =>
        b.channel === channel || (list === "writes" && tagKey(b.tag) === tagKey(tag)),
    );
    // The Core keys a binding by its channel. A remove of a missing key does nothing,
    // and one of the channel clears a binding stored since the controller was read.
    const keys = new Set([channel, ...replaced.map((b) => b.channel)].map(String));
    edits.push(
      ...[...keys].map((key) => logix.controller.remove({ path: [list], key })),
      // No entry has an empty key, so the binding goes last.
      logix.controller.insert({
        path: [list],
        value: { key: String(channel), tag, channel },
        after: "",
      }),
    );
    bindings = [...bindings.filter((b) => !replaced.includes(b)), { tag, channel }];
  }
  if (edits.length > 0) await client.logix.controllers.dispatch(controller.key, edits);
};

interface Config<C extends Channel> {
  device?: logix.controller.Key;
  channels: C[];
}

/**
 * Gives each enabled task channel of config its channel, creates the missing ones, and
 * binds them to their tags on the controller.
 * @returns the config, and the rack of its controller.
 */
export const configure = async <C extends Channel, Cfg extends Config<C>>(
  client: Synnax,
  config: Cfg,
  side: Side<C>,
): Promise<[Cfg, rack.Key]> => {
  if (config.device == null) throw new Error("Select a controller for the task");
  const controller = await client.logix.controllers.retrieve({ key: config.device });
  const { channels, creates } = await Task.planChannels(client, (planner) =>
    planChannels(planner, controller, config.channels, side),
  );
  const missing = config.channels.flatMap(({ key, dataType }) => {
    const name = creates.get(key);
    return name == null ? [] : [{ key, name, dataType }];
  });
  await Task.withNewChannels(client, async (create) => {
    const created = await create(
      missing.map(({ name, dataType }) => ({ name, dataType })),
    );
    created.forEach(({ key }, i) => channels.set(missing[i].key, key));
    const wanted: Binding[] = [];
    config.channels = config.channels.map((c) => {
      const channel = channels.get(c.key);
      if (channel == null) return c;
      wanted.push({ tag: c.tag, channel });
      return { ...c, ...side.set(channel) };
    });
    await bind(client, controller, side.bindings, wanted);
  });
  return [config, controller.rack];
};
