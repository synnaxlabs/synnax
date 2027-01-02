// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, rack, resource, serial } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid } from "@synnaxlabs/x";
import * as z from "zod";

import { Device } from "@/platform/device";

const RESOURCE_NAME = "Serial port";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = serial.port.RetrieveSingleParams;

/** The serial ports, with their statuses. `use` suspends until one loads. */
export const { use, useRetrieve, useMultiple, useDelete } = Device.createQueries<
  serial.port.Port,
  serial.port.RetrieveRequest,
  serial.port.Action
>({
  name: RESOURCE_NAME,
  pluralName: "Serial ports",
  table: (client) => client.serial.ports,
  set: serial.port.set,
});

const IDENTITY_FIELDS = ["rack", "name", "path", "line"] as const;

const PICKED = { rack: true, name: true, path: true, line: true } as const;

/**
 * The fields of a port that its connect form edits. An empty key is a new port. The
 * form labels the path "Port", so its error names the port.
 */
export const formSchema = serial.port.portZ.pick(PICKED).extend({
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
  path: z.string().min(1, "Port is required"),
  key: serial.port.keyZ.or(z.literal("")),
  status: serial.port.statusZ.optional(),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

export const INITIAL_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "",
  path: "",
  line: serial.port.lineZ.parse({}),
};

/**
 * The connect form of a serial port. A save creates the port when the Core has no port
 * with the form's key, else sets each identity field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.serial.ports.retrieve(query),
  update: async ({ client, value, set, stored }) => {
    const { key: formKey, status: _, ...identity } = value();
    let key = formKey;
    let base: Partial<serial.port.Port> | undefined = stored;
    if (base == null)
      if (primitive.isZero(key)) {
        key = uuid.create();
        set(formPath.key, key);
      } else
        // An earlier create with this key may have committed before its reply was lost.
        [base] = await client.serial.ports.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.serial.ports.create({ ...identity, key });
      return;
    }
    const edits = actions.diffFields(serial.port.portZ, base, identity, [
      ...IDENTITY_FIELDS,
    ]);
    if (edits.length > 0) await client.serial.ports.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, get, reset, set }) => [
    client.serial.ports.onSet((changed) => {
      if (changed.key !== key) return;
      const status = get(formPath.status, { optional: true })?.value;
      reset(formSchema.parse({ ...changed, status }));
    }),
    client.statuses.onSet((changed) => {
      const { owner } = changed;
      if (owner == null || !resource.idsEqual(owner, serial.port.resourceID(key)))
        return;
      set(formPath.status, serial.port.statusZ.parse(changed));
    }),
  ],
});
