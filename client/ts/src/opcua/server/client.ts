// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeSpan, type record, TimeSpan } from "@synnaxlabs/x";

import { group } from "@/group";
import { createOf, reduceAll } from "@/opcua/server/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/opcua/server/actions.gen";
import {
  BROWSE_COMMAND_TYPE,
  BROWSE_VARIABLES_COMMAND_TYPE,
  type BrowseParams,
  type BrowseResult,
  browseResultZ,
  type BrowseVariablesParams,
  type BrowseVariablesResult,
  browseVariablesResultZ,
  SCAN_TYPE,
  scanSchemas,
} from "@/opcua/server/browse";
import {
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Server,
  serverZ,
  type Status,
  statusZ,
} from "@/opcua/server/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/opcua/server/where.gen";
import type { rack } from "@/rack";
import { status } from "@/status";
import { statused } from "@/statused";
import type { task } from "@/task";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_opcua_server_set";
export const DELETE_CHANNEL_NAME = "sy_opcua_server_delete";
export const ACTION_CHANNEL_NAME = "sy_opcua_server_action_set";

type Stored = Omit<Server, "status">;

const schemas = statused.createSchemas(keyZ, retrieveRequestZ, retrieveInputZ);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {
  tasks: task.Client;
}

type ServerRef = Key | { key: Key; rack: rack.Key };

interface ScanCommand {
  type: string;
  args: record.Unknown;
  timeout: CrudeTimeSpan;
}

/**
 * Client creates, retrieves, dispatches to, and deletes OPC UA servers.
 *
 * create gives each new server a pending status. It throws a ValidationError if a
 * server is invalid or its key exists, or if its rack, password, or certificates do not
 * exist.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "servers"
> {
  /**
   * Builds requests that move servers between groups. The group must sit under the rack
   * of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );
  /** Moves records into a group, or out of their group when the group is null. */
  readonly setGroup: group.SetGroup<Key>;
  private readonly tasks: task.Client;

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "opcua_server",
      name: "opcua.server",
      table: "OPC UA servers",
      prose: "OPC UA server",
      path: "/opcua/server",
      records: "servers",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: serverZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      request: statused.grouped({ cursor, compareCursors, matches, serverComputed }),
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
    this.setGroup = group.createSetGroup(cfg.unary, this.setGroupRequest);
    this.tasks = cfg.tasks;
  }

  /**
   * Lists the children of a node through the OPC UA scan task of the rack of the
   * server.
   * @param server - The server, or its key.
   * @throws {NotFoundError} if the server does not exist, or if its rack has no OPC UA
   * scan task.
   * @throws {Error} with the status of the reply if the Driver cannot browse the node,
   * or once the timeout passes.
   */
  async browse(
    server: ServerRef,
    { nodeId = "", field = "", timeout = TimeSpan.seconds(10) }: BrowseParams = {},
  ): Promise<BrowseResult> {
    const reply = await this.executeScanCommand(server, {
      type: BROWSE_COMMAND_TYPE,
      args: { node_id: nodeId, field },
      timeout,
    });
    const result: BrowseResult = browseResultZ.parse(reply.details.data);
    if (reply.variant === "warning") result.warning = reply.description;
    return result;
  }

  /**
   * Lists the variables under a node at any depth, through objects but not through
   * variables, with the OPC UA scan task of the rack of the server.
   * @param server - The server, or its key.
   * @throws {NotFoundError} if the server does not exist, or if its rack has no OPC UA
   * scan task.
   * @throws {Error} with the status of the reply if the Driver cannot search the node,
   * or once the timeout passes.
   */
  async browseVariables(
    server: ServerRef,
    { nodeId = "", timeout = TimeSpan.seconds(30) }: BrowseVariablesParams = {},
  ): Promise<BrowseVariablesResult> {
    const reply = await this.executeScanCommand(server, {
      type: BROWSE_VARIABLES_COMMAND_TYPE,
      args: { node_id: nodeId },
      timeout,
    });
    return browseVariablesResultZ.parse(reply.details.data);
  }

  private async executeScanCommand(
    server: ServerRef,
    { type, args, timeout }: ScanCommand,
  ): Promise<task.Status<(typeof scanSchemas)["statusData"]>> {
    const { key, rack } =
      typeof server === "string" ? await this.retrieve(server) : server;
    const scan = await this.tasks.retrieve({
      type: SCAN_TYPE,
      rack,
      one: true,
      schemas: scanSchemas,
    });
    const reply = await scan.executeCommandSync({
      type,
      args: { device: key, ...args },
      timeout,
    });
    if (reply.variant === "error") throw status.toError(reply);
    return reply;
  }
}
