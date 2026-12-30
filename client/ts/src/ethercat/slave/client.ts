// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createOf, reduceAll } from "@/ethercat/slave/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/ethercat/slave/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Slave,
  slaveZ,
  type Status,
  statusZ,
} from "@/ethercat/slave/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/ethercat/slave/where.gen";
import { project } from "@/project";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_ethercat_slave_set";
export const ACTION_CHANNEL_NAME = "sy_ethercat_slave_action_set";
export const DELETE_CHANNEL_NAME = "sy_ethercat_slave_delete";

type Stored = Omit<Slave, "status">;

const schemas = statused.createSchemas(keyZ, retrieveRequestZ, retrieveInputZ);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {}

/**
 * Client creates, retrieves, and deletes EtherCAT slaves.
 *
 * create gives each new slave a pending status. It throws a ValidationError if a slave
 * is invalid, its rack or master does not exist, or a slave with its key exists.
 *
 * delete leaves the deleted keys in the bus order of each master.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "slaves"
> {
  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "ethercat_slave",
      name: "ethercat.slave",
      table: "EtherCAT slaves",
      prose: "EtherCAT slave",
      path: "/ethercat/slave",
      records: "slaves",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: slaveZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      request: {
        list: { cursor, compare: compareCursors },
        matches: (d, req) => matches(project.MEMBER_LINES, d, req.where),
        serverComputed: (req) => serverComputed(project.MEMBER_LINES, req.where),
      },
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
  }

  /**
   * Gives the slave the module of another slave of the same product on its bus, such as
   * the unit that takes the place of a broken one, then deletes the other slave. The
   * slave keeps its name, tasks, and channels. The Core first stops the tasks that run
   * on the bus, and they stay stopped.
   * @throws {NotFoundError} if either slave does not exist.
   * @throws {PathError} if the slaves differ in product or bus.
   * @throws {ValidationError} if a task uses the replacement or does not stop in time.
   */
  async replace(key: Key, replacement: Key): Promise<void> {
    await this.replaceRequest(key, replacement);
  }
}
