// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient } from "@synnaxlabs/freighter";
import { array } from "@synnaxlabs/x";
import * as z from "zod";

import { type Backup, backupZ, type Key, keyZ } from "@/link/backup/types.gen";
import type { resource } from "@/resource";

/**
 * The right to each backup that the Core keeps of a linked Core: retrieve to list them,
 * create to download one, and delete to delete one.
 */
export const RESOURCE_ID: resource.ID = { type: "builtin", key: "link_backup" };

const RETRIEVE_ENDPOINT = "/link/backup/retrieve";
const DOWNLOAD_ENDPOINT = "/link/backup/download";
const DELETE_ENDPOINT = "/link/backup/delete";

const emptyZ = z.object({});
const retrieveResZ = z.object({ backups: backupZ.array() });
const deleteReqZ = z.object({ backups: keyZ.array() });

export interface ClientConfig {
  unary: UnaryClient;
  file: FileTransport;
}

/**
 * Client lists, downloads, and deletes the backups that this Core keeps of the Cores
 * that its links lead to. It makes them for each link with `backups`.
 */
export class Client {
  private readonly cfg: ClientConfig;

  constructor(cfg: ClientConfig) {
    this.cfg = cfg;
  }

  /**
   * Lists the backups of every linked Core, those of one Core together and the oldest
   * first. A backup stays when its link is deleted or keeps no more backups. Another
   * link to the same Core then deletes those over its own number to keep.
   * @throws {AccessDeniedError} if the caller lacks permission to retrieve backups.
   */
  async retrieve(): Promise<Backup[]> {
    const { backups } = await this.cfg.unary.send(
      RETRIEVE_ENDPOINT,
      {},
      emptyZ,
      retrieveResZ,
    );
    return backups;
  }

  /**
   * Downloads a backup. It holds the password hashes and the encrypted secrets of the
   * linked Core, so keep it as safe as that Core itself. Keep a copy of the
   * `secrets.key` file of that Core too. The backup does not hold it, and without it a
   * restore clears the secret values and the passwords.
   * @returns the backup as a stream of the bytes of a tar archive. The stream fails
   * when the archive is not complete.
   * @throws {AccessDeniedError} if the caller lacks create on {@link RESOURCE_ID}, or
   * calls through a link. The right to back up this Core is not enough.
   * @throws {NotFoundError} if this Core keeps no such backup.
   */
  async download({ core, time }: Key): Promise<ReadableStream<Uint8Array>> {
    return await this.cfg.file.download(DOWNLOAD_ENDPOINT, { core, time }, keyZ, {
      encoding: "TAR",
    });
  }

  /**
   * Deletes backups, and ignores those that do not exist. When the newest backup of a
   * Core goes, its link makes a new one within a minute.
   * @throws {AccessDeniedError} if the caller lacks permission to delete backups.
   */
  async delete(backups: Key | Key[]): Promise<void> {
    await this.cfg.unary.send(
      DELETE_ENDPOINT,
      { backups: array.toArray(backups).map(({ core, time }) => ({ core, time })) },
      deleteReqZ,
      emptyZ,
    );
  }
}
