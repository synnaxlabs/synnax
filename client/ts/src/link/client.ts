// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport } from "@synnaxlabs/freighter";

import type Synnax from "@/client";
import { createOf, reduceAll } from "@/link/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/link/actions.gen";
import { backup } from "@/link/backup";
import { linkCopy } from "@/link/copy";
import {
  type Key,
  keyZ,
  type Link,
  linkZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/link/types.gen";
import {
  compareCursors,
  cursor,
  type Lines,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/link/where.gen";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_core_link_set";
export const ACTION_CHANNEL_NAME = "sy_core_link_action_set";
export const DELETE_CHANNEL_NAME = "sy_core_link_delete";

type Stored = Omit<Link, "status">;

const schemas = statused.createSchemas(keyZ, retrieveRequestZ, retrieveInputZ);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

export interface ClientConfig extends statused.Config {
  file: FileTransport;
  /** Creates a client of the Core that the link with the key leads to. */
  connect: (key: Key) => Synnax;
}

const LINES: Lines = {
  users: ({ route: { user } }, users) => user != null && users.includes(user),
};

/**
 * Client creates, retrieves, edits, and deletes the links of this Core to other Cores.
 *
 * create gives each new link a status. It throws a ValidationError if a link is invalid
 * or its key or name exists, if this Core has no name, if another link has its user, or
 * if it names a secret or a certificate that does not exist or is a file of a rack
 * other than this Core's own.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  New,
  "links"
> {
  /** The client of the backups that this Core keeps of the linked Cores. */
  readonly backups: backup.Client;
  /** The client of the tasks that copy channels to the linked Cores. */
  readonly copies: linkCopy.Client;
  private readonly connect: ClientConfig["connect"];

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "core_link",
      name: "link",
      table: "Links",
      prose: "link",
      path: "/link",
      records: "links",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: linkZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      request: {
        list: { cursor, compare: compareCursors },
        matches: (d, req) => matches(LINES, d, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
      createUnkeyed: true,
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
    this.backups = new backup.Client(cfg);
    this.copies = new linkCopy.Client(cfg);
    this.connect = cfg.connect;
  }

  /**
   * Opens a client of the Core that a link leads to. This Core passes its calls on, and
   * they can do what both the person here and the user of the link can. Its own links
   * lead one Core further.
   *
   * Close the client when you are done with it. It uses the login of this client, so
   * close it before this one, which does not close it.
   * @param link - The key or the name of the link. A string in the format of a key is a
   * key, and any other string is a name.
   * @throws {NotFoundError} if no link has the key or the name.
   */
  async open(link: Key | string): Promise<Synnax> {
    const { key } = await this.retrieve(
      keyZ.safeParse(link).success ? { key: link } : { name: link },
    );
    return this.connect(key);
  }
}
