// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient } from "@synnaxlabs/freighter";
import * as z from "zod";

import { type Info, infoZ, type LogEntry, logEntryZ } from "@/installation/types.gen";
import type { resource } from "@/resource";

const retrieveResZ = z.object({ installation: infoZ.nullable() });
const retrieveLogResZ = z.object({ entries: logEntryZ.array() });

/**
 * The installation as an access control object. A user with update on it is an
 * administrator of the Core.
 */
export const RESOURCE_ID: resource.ID = { type: "builtin", key: "version" };

export interface ClientParams {
  unary: UnaryClient;
  file: FileTransport;
}

/**
 * Reads the state of the service that runs the Core, and restarts it. Each method
 * rejects with an AccessDeniedError when the caller is no administrator of the Core.
 */
export class Client {
  private readonly unary: UnaryClient;
  private readonly file: FileTransport;

  constructor({ unary, file }: ClientParams) {
    this.unary = unary;
    this.file = file;
  }

  /**
   * @returns the state of the Core, its last backup, and its free disk space, or null
   * when the Core does not run as a service.
   */
  async retrieve(): Promise<Info | null> {
    const { installation } = await this.unary.send(
      "/installation/retrieve",
      undefined,
      z.void(),
      retrieveResZ,
    );
    return installation;
  }

  /**
   * @returns the end of the log of the Core, oldest entry first.
   * @throws {NotFoundError} if the Core does not run as a service.
   */
  async retrieveLog(): Promise<LogEntry[]> {
    const { entries } = await this.unary.send(
      "/installation/log/retrieve",
      undefined,
      z.void(),
      retrieveLogResZ,
    );
    return entries;
  }

  /**
   * Retrieves one zip archive with what helps to find a problem of the Core: versions,
   * the state of the service, the end of the log, and the config file with each secret
   * removed.
   * @returns the archive as a stream of bytes.
   * @throws {NotFoundError} if the Core does not run as a service.
   */
  async retrieveSupportFile(): Promise<ReadableStream<Uint8Array>> {
    return await this.file.download("/installation/support-file", undefined, z.void(), {
      encoding: "ZIP",
    });
  }

  /**
   * Restarts the Core. It resolves before the Core stops.
   * @throws {NotFoundError} if the Core does not run as a service.
   * @throws {ValidationError} if the system does not start the Core again.
   */
  async restart(): Promise<void> {
    await this.unary.send("/installation/restart", undefined, z.void(), z.unknown());
  }
}
