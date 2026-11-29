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
import { deep, patch } from "@synnaxlabs/x";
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

// The key is not a field that a save edits.
const editedZ = formSchema.omit({ key: true });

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
  update: async ({ client, value, set, stored }) => {
    const { key, ...next } = value();
    if (key == null || stored == null) {
      const created = await client.opcua.servers.create(next);
      set(path.key, created.key);
      return;
    }
    const { key: _, ...base } = stored;
    const actions = patch.diff(editedZ, base, next);
    await client.opcua.servers.dispatch(
      key,
      actions.map((action) =>
        patch.camelToSnake(action, { schema: editedZ, data: base }),
      ),
    );
  },
});
