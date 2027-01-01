// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient } from "@synnaxlabs/freighter";
import * as z from "zod";

import type { connection } from "@/connection";
import type { resource } from "@/resource";

/** The right to name the Core is to update this object. */
export const RESOURCE_ID: resource.ID = { type: "builtin", key: "core" };

/** The right to back up the Core is to create on this object. */
export const BACKUP_RESOURCE_ID: resource.ID = { type: "builtin", key: "backup" };

const RENAME_ENDPOINT = "/core/rename";
const BACKUP_ENDPOINT = "/core/backup";

const renameReqZ = z.object({ name: z.string() });
const emptyResZ = z.object({});

export interface ClientParams {
  unary: UnaryClient;
  file: FileTransport;
  connection: connection.Handle;
}

export class Client {
  private readonly params: ClientParams;

  constructor(params: ClientParams) {
    this.params = params;
  }

  /**
   * Gives the Core a name, in place of any that it holds. Every client then reads it
   * from the details of its connection status. Anyone who can reach the Core sees the
   * name before a login, so do not put a secret in it.
   * @throws {ValidationError} if the name is empty or longer than 256 characters.
   * @throws {AccessDeniedError} if the caller lacks permission to name the Core.
   */
  async rename(name: string): Promise<void> {
    await this.params.unary.send(RENAME_ENDPOINT, { name }, renameReqZ, emptyResZ);
    this.params.connection.retryNow();
  }

  /**
   * Makes a backup of the metadata of the Core: every record, but no telemetry. The
   * Core stays in use. The backup holds the password hashes and the encrypted secrets
   * of the Core, so keep it as safe as the Core itself. Keep a copy of the
   * `secrets.key` file too. The backup does not hold it, and without it a restore
   * clears the secret values and the passwords.
   * @returns the backup as a stream of the bytes of a tar archive. The stream fails
   * when the archive is not complete.
   * @throws {AccessDeniedError} if the caller lacks permission to create a backup.
   * @throws {DiskFullError} if the disk of the Core has no room for a backup.
   */
  async retrieveBackup(): Promise<ReadableStream<Uint8Array>> {
    return await this.params.file.download(BACKUP_ENDPOINT, undefined, z.void(), {
      encoding: "TAR",
    });
  }
}
