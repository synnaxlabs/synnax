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

/** The type of the task that keeps backups of a linked Core on this one. */
export const TASK_TYPE = "link_backup";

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
 * that its links lead to. A task of the type `link_backup` makes them.
 */
export class Client {
  private readonly cfg: ClientConfig;

  constructor(cfg: ClientConfig) {
    this.cfg = cfg;
  }

  /**
   * Lists the backups of every link, those of one link together and the oldest first. A
   * backup stays when its task or its link is deleted.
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
   * @throws {AccessDeniedError} if the caller lacks permission to create a backup, or
   * calls through a link.
   * @throws {NotFoundError} if this Core keeps no such backup.
   */
  async download({ link, time }: Key): Promise<ReadableStream<Uint8Array>> {
    return await this.cfg.file.download(DOWNLOAD_ENDPOINT, { link, time }, keyZ, {
      encoding: "TAR",
    });
  }

  /**
   * Deletes backups, and ignores those that do not exist. When the newest backup of a
   * link goes, its task makes a new one at its next look.
   * @throws {AccessDeniedError} if the caller lacks permission to delete backups.
   */
  async delete(backups: Key | Key[]): Promise<void> {
    await this.cfg.unary.send(
      DELETE_ENDPOINT,
      { backups: array.toArray(backups).map(({ link, time }) => ({ link, time })) },
      deleteReqZ,
      emptyZ,
    );
  }
}
