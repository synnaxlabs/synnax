// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, type rack, type Synnax, ValidationError } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { caseconv, deep, verbs } from "@synnaxlabs/x";

import {
  clashMessage,
  findClash,
  retrieveHolders,
} from "@/feature/ethercat/device/identifier";
import { Device } from "@/platform/device";

const RESOURCE_NAME = "EtherCAT slave";

export type RetrieveQuery = ethercat.slave.RetrieveSingleParams;

/** The EtherCAT slaves, with their statuses. `useSuspended` waits for one to load. */
export const {
  use: useSuspended,
  useRetrieve,
  useRetrieveMultiple,
  useRename,
  useDelete,
} = Device.createQueries<
  ethercat.slave.Slave,
  ethercat.slave.RetrieveRequest,
  ethercat.slave.Action
>({
  name: RESOURCE_NAME,
  pluralName: "EtherCAT slaves",
  table: (client) => client.ethercat.slaves,
  set: ethercat.slave.set,
});

type Field = keyof Omit<ethercat.slave.Slave, "key" | "status">;

/**
 * @returns an action for each field that differs between base and next, in the form
 * the Core stores: a set, or a remove for a field that next does not hold.
 */
export const diff = (
  base: ethercat.slave.Slave,
  next: ethercat.slave.Slave,
  fields: Field[],
): ethercat.slave.Action[] =>
  fields.flatMap((field) => {
    if (deep.equal(base[field], next[field])) return [];
    const { path, convert } = caseconv.camelToSnakePath([field], {
      schema: ethercat.slave.slaveZ,
    });
    const value = next[field];
    if (value === undefined) return [ethercat.slave.remove({ path: [], key: path[0] })];
    return [ethercat.slave.set({ path, value: convert(value) })];
  });

/** The slaves with the keys, with their statuses. None without keys. */
export const useRetrieveByKeys = (
  keys: ethercat.slave.Key[],
): Flux.Result<ethercat.slave.Slave[]> =>
  useRetrieveMultiple(keys.length === 0 ? null : { where: { key: { in: keys } } });

/** The slaves on the rack, with their statuses. None without a rack. */
export const useRetrieveOnRack = (
  rack: rack.Key | undefined,
): Flux.Result<ethercat.slave.Slave[]> =>
  useRetrieveMultiple(rack == null ? null : { where: { rack: { eq: rack } } });

/**
 * @throws {ValidationError} if another slave or device, legacy or typed, has an
 * identifier that gives the same channel names.
 */
const checkClash = async (
  client: Synnax,
  key: ethercat.slave.Key,
  identifier: string,
): Promise<void> => {
  const other = findClash({ key, identifier }, await retrieveHolders(client));
  if (other != null) throw new ValidationError(clashMessage(other));
};

export interface SaveParams extends Pick<
  ethercat.slave.Slave,
  "key" | "name" | "identifier"
> {}

/** Names an EtherCAT slave and sets its identifier in one atomic write. */
export const { useUpdate: useSave } = Flux.createUpdate<SaveParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, name, identifier } = data;
    await checkClash(client, key, identifier);
    await client.ethercat.slaves.dispatch(key, [
      ethercat.slave.set({ path: ["name"], value: name }),
      ethercat.slave.set({ path: ["identifier"], value: identifier }),
    ]);
    return data;
  },
});

export interface ChangeIdentifierParams extends Pick<
  ethercat.slave.Slave,
  "key" | "identifier"
> {}

export const { useUpdate: useChangeIdentifier } =
  Flux.createUpdate<ChangeIdentifierParams>({
    name: "EtherCAT slave identifier",
    verbs: { present: "change", past: "changed", participle: "changing" },
    update: async ({ client, data }) => {
      const { key, identifier } = data;
      await checkClash(client, key, identifier);
      await client.ethercat.slaves.dispatch(
        key,
        ethercat.slave.set({ path: ["identifier"], value: identifier }),
      );
      return data;
    },
  });

export const useReplace = Device.createUseReplace({
  name: RESOURCE_NAME,
  replace: async (client, { key, replacement }) =>
    await client.ethercat.slaves.replace(key, replacement),
  // The Core stops every task on the bus.
  affected: async (client, key) => {
    const { master } = await client.ethercat.slaves.retrieve({ key });
    const slaves = await client.ethercat.slaves.retrieve({
      where: { master: { eq: master } },
    });
    return slaves.map((s) => ethercat.slave.resourceID(s.key));
  },
});
