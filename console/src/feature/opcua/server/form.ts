// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { caseconv, deep, narrow } from "@synnaxlabs/x";
import type { z } from "zod";

/** The fields of a server that the connect form edits. The key is absent until the
 * form creates the server. */
export const formSchema = opcua.server.serverZ
  .pick({ rack: true, name: true, connection: true })
  .extend({ key: opcua.server.keyZ.optional() });

export interface FormValues extends z.infer<typeof formSchema> {}

const path = deep.path<FormValues>();

export const ZERO_FORM_VALUES: FormValues = {
  rack: 0,
  name: "OPC UA server",
  connection: {
    endpoint: "",
    auth: { type: "anonymous" },
    security: { mode: "none" },
    clientTimeout: 5_000_000_000,
    secureChannelLifetime: 600_000_000_000,
    sessionTimeout: 1_200_000_000_000,
  },
};

export type FormQuery = { key: opcua.server.Key };

const FIELDS: Array<"rack" | "name" | "connection"> = ["rack", "name", "connection"];

const DISCRIMINATORS = ["type", "mode"];

const sameVariant = (a: Record<string, unknown>, b: Record<string, unknown>) =>
  DISCRIMINATORS.every((d) => a[d] === b[d]);

/**
 * @returns the actions that turn stored into next. Each action edits the deepest field
 * that changed, so a concurrent edit to another field, such as a pinned server
 * certificate, survives. A change of union variant sets the whole union.
 */
const diff = (
  path: string[],
  stored: unknown,
  next: unknown,
): opcua.server.Action[] => {
  if (deep.equal(stored, next)) return [];
  if (!narrow.isObject(stored) || !narrow.isObject(next) || !sameVariant(stored, next))
    return next === undefined
      ? [opcua.server.remove({ path: path.slice(0, -1), key: path[path.length - 1] })]
      : [opcua.server.set({ path, value: next })];
  const keys = new Set([...Object.keys(stored), ...Object.keys(next)]);
  return [...keys].flatMap((k) => diff([...path, k], stored[k], next[k]));
};

/** Converts an action on the camelCase form values to the snake_case server paths. */
const toServerPaths = (
  stored: opcua.server.Server,
  action: opcua.server.Action,
): opcua.server.Action => {
  if (action.type === "set") {
    const { path, convert } = caseconv.camelToSnakePath(action.set.path, {
      schema: opcua.server.serverZ,
      data: stored,
    });
    return opcua.server.set({ path, value: convert(action.set.value) });
  }
  if (action.type === "remove") {
    const { path } = caseconv.camelToSnakePath(
      [...action.remove.path, action.remove.key],
      { schema: opcua.server.serverZ, data: stored },
    );
    return opcua.server.remove({ path: path.slice(0, -1), key: path[path.length - 1] });
  }
  throw new Error(`The connect form does not send ${action.type} actions.`);
};

/**
 * A form over the rack, name, and connection of an OPC UA server. The first save of a
 * new server creates it. A save of a stored server dispatches the fields that changed.
 */
export const useForm = Flux.createForm<FormQuery, typeof formSchema>({
  name: "OPC UA server",
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query: { key } }) => {
    const { rack, name, connection } = await client.opcua.servers.retrieve({ key });
    return { key, rack, name, connection };
  },
  update: async ({ client, value, set }) => {
    const { key, ...rest } = value();
    if (key == null) {
      const created = await client.opcua.servers.create(rest);
      set(path.key, created.key);
      return;
    }
    const stored = await client.opcua.servers.retrieve({ key });
    const actions = FIELDS.flatMap((field) =>
      diff([field], stored[field], rest[field]),
    );
    await client.opcua.servers.dispatch(
      key,
      actions.map((a) => toServerPaths(stored, a)),
    );
  },
});
