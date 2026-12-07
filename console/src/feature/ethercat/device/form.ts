// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { z } from "zod";

import { diff } from "@/feature/ethercat/slave/queries";

/**
 * The fields of a slave that the configure form shows. A startup parameter holds any
 * data type while the user edits it, and the save checks that its value fits.
 */
export const formSchema = ethercat.slave.slaveZ
  .pick({
    key: true,
    rack: true,
    master: true,
    name: true,
    identifier: true,
    vendorId: true,
    productCode: true,
    revision: true,
    pdos: true,
    opModes: true,
    opMode: true,
    settings: true,
  })
  .extend({ startupParameters: ethercat.startupParameterZ.array() });

export interface FormValues extends z.infer<typeof formSchema> {}

export const path = deep.path<FormValues>();

const ZERO_FORM_VALUES: FormValues = {
  key: "",
  rack: 0,
  master: "",
  name: "",
  identifier: "",
  vendorId: 0,
  productCode: 0,
  revision: 0,
  pdos: { inputs: [], outputs: [] },
  opModes: [],
  startupParameters: [],
};

export type FormQuery = { key: ethercat.slave.Key };

/**
 * A form over the name, identifier, sync mode, and startup parameters of a slave. A
 * save dispatches the fields that changed.
 * @throws {Error} on save if a startup parameter holds a value its type cannot hold.
 */
export const useForm = Flux.createForm<FormQuery, typeof formSchema>({
  name: "EtherCAT module",
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query: { key } }) =>
    formSchema.parse(await client.ethercat.slaves.retrieve({ key })),
  update: async ({ client, value }) => {
    const next = value();
    const base = await client.ethercat.slaves.retrieve({ key: next.key });
    const edits = diff(
      base,
      {
        ...base,
        name: next.name,
        identifier: next.identifier,
        opMode: next.opMode,
        startupParameters: ethercat.slave.startupParameterZ
          .array()
          .parse(next.startupParameters),
      },
      ["name", "identifier", "opMode", "startupParameters"],
    );
    if (edits.length > 0) await client.ethercat.slaves.dispatch(next.key, edits);
  },
});
