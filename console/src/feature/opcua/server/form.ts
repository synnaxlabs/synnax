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
import { deep, patch, zod } from "@synnaxlabs/x";
import type { z } from "zod";

/** The fields of a server that the connect form edits. The key is absent until the
 * form creates the server. */
export const formSchema = opcua.server.serverZ.pick({ rack: true, name: true }).extend({
  key: opcua.server.keyZ.optional(),
  connection: opcua.server.connectionZ.extend({
    endpoint: opcua.server.connectionZ.shape.endpoint.refine(
      (endpoint) => /^opc\.tcp:\/\/[^/\s]+/.test(endpoint),
      {
        error:
          "Endpoint must be opc.tcp://host:port, for example opc.tcp://localhost:4840",
        when: zod.filled,
      },
    ),
  }),
});

export interface FormValues extends z.infer<typeof formSchema> {}

const path = deep.path<FormValues>();

export const ZERO_FORM_VALUES: FormValues = {
  rack: 0,
  name: "OPC UA server",
  connection: {
    endpoint: "opc.tcp://",
    auth: { type: "anonymous" },
    security: { mode: "none" },
    clientTimeout: 5_000_000_000,
    secureChannelLifetime: 600_000_000_000,
    sessionTimeout: 1_200_000_000_000,
  },
};

export type FormQuery = { key: opcua.server.Key };

const editedZ = formSchema.omit({ key: true });

type Edited = z.infer<typeof editedZ>;

const diff = (base: Edited, next: Edited): opcua.server.Action[] =>
  patch
    .diff(editedZ, base, next)
    .map((action) => patch.camelToSnake(action, { schema: editedZ, data: base }));

/** @returns the trust actions that change a server trust of from into to. */
const trustActions = (
  from: opcua.server.Trust,
  to: opcua.server.Trust,
  { endpoint, policy }: Pick<opcua.server.PinPayload, "endpoint" | "policy">,
): opcua.server.Action[] => {
  if (deep.equal(from, to)) return [];
  switch (to.type) {
    case "first_use":
      return [opcua.server.resetTrust({})];
    case "validation_disabled":
      return [opcua.server.disableValidation({})];
    case "pinned": {
      const { certificate } = to;
      const pin = opcua.server.pin({ endpoint, policy, certificate });
      // A pin of the certificate that the server already pins confirms it. Any other
      // pin changes only a connection that trusts the first certificate.
      const direct =
        from.type === "first_use" ||
        (from.type === "pinned" && from.certificate === certificate);
      return direct ? [pin] : [opcua.server.resetTrust({}), pin];
    }
  }
};

/**
 * A form over the rack, name, and connection of an OPC UA server. The first save of a
 * new server creates it. A save of a stored server dispatches the fields that changed,
 * and trust actions for a changed server trust.
 */
export const useForm = Flux.createForm<FormQuery, typeof formSchema>({
  name: "OPC UA server",
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query: { key } }) => {
    const { rack, name, connection } = await client.opcua.servers.retrieve({ key });
    return { key, rack, name, connection };
  },
  update: async ({ client, value, set, stored }) => {
    const { key, ...next } = value();
    if (key == null || stored == null) {
      const created = await client.opcua.servers.create(next);
      set(path.key, created.key);
      return;
    }
    const { key: _, ...base } = stored;
    const { security } = next.connection;
    if (security.mode === "none") {
      await client.opcua.servers.dispatch(key, diff(base, next));
      return;
    }
    // The Core changes a stored trust only through a trust action, and starts a newly
    // secured connection at first use.
    const prev = base.connection.security;
    const from: opcua.server.Trust =
      prev.mode === "none" ? { type: "first_use" } : prev.serverTrust;
    const kept = {
      ...next,
      connection: { ...next.connection, security: { ...security, serverTrust: from } },
    };
    await client.opcua.servers.dispatch(key, [
      ...diff(base, kept),
      ...trustActions(from, security.serverTrust, {
        endpoint: next.connection.endpoint,
        policy: security.policy,
      }),
    ]);
  },
});
