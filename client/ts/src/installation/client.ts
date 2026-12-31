// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient } from "@synnaxlabs/freighter";
import { TimeStamp } from "@synnaxlabs/x";
import * as z from "zod";

import { type Info, infoZ, type LogEntry, logEntryZ } from "@/installation/types.gen";
import type { resource } from "@/resource";

const retrieveResZ = z.object({ installation: infoZ.nullable() });
const retrieveLogResZ = z.object({ entries: logEntryZ.array() });
const updateReqZ = z.object({ version: z.string(), whenIdle: z.boolean() });

const updateStateZ = z.object({
  state: z.object({
    version: z.string(),
    phase: z.string(),
    diskFull: z.boolean().default(false),
    activities: z
      .object({
        type: z.string(),
        name: z.string(),
        started: TimeStamp.z,
        autoStart: z.boolean().optional(),
      })
      .array()
      .default(() => []),
  }),
  update: z
    .object({
      from: z.string(),
      to: z.string().optional(),
      phase: z.string(),
      step: z.string(),
      undo: z.boolean(),
      started: TimeStamp.z,
      error: z.string().optional(),
    })
    .optional(),
  updateBlocks: z
    .string()
    .array()
    .default(() => []),
  refusedVersion: z.string().optional(),
});
const retrieveUpdateResZ = z.object({ installation: updateStateZ.nullable() });

/**
 * The part of the info of a Core that an update of linked Cores needs. A newer release
 * can add a value to a phase, a step, or a block, so each of them is any text.
 */
export interface UpdateState extends z.infer<typeof updateStateZ> {}

/**
 * The installation as an access control object. A user with update on it is an
 * administrator of the Core.
 */
export const RESOURCE_ID: resource.ID = { type: "builtin", key: "version" };

/** Options of {@link Client.update}. */
export interface UpdateOptions {
  /** Whether the Core gets the version now, and installs it once nothing records. */
  whenIdle?: boolean;
}

export interface ClientParams {
  unary: UnaryClient;
  file: FileTransport;
}

/**
 * Reads the state of the service that runs the Core, restarts it, and updates it. Each
 * method rejects with an AccessDeniedError when the caller is no administrator of the
 * Core.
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
   * Retrieves how an update of the Core goes, also from a Core that has a newer release
   * than this client. Our own update of linked Cores uses it. A script calls
   * {@link retrieve}, which returns the whole state.
   * @returns null when the Core does not run as a service.
   * @internal
   */
  async retrieveUpdate(): Promise<UpdateState | null> {
    const { installation } = await this.unary.send(
      "/installation/retrieve",
      undefined,
      z.void(),
      retrieveUpdateResZ,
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

  /**
   * Updates the Core. It resolves when the update has started, before the Core stops.
   * {@link retrieve} then returns its steps and its result.
   * @param version - A newer release of the Core, such as `0.64.0`.
   * @throws {NotFoundError} if the Core does not run as a service.
   * @throws {ValidationError} if the Core cannot update to the version, or does not let
   * this connection update it.
   */
  async update(
    version: string,
    { whenIdle = false }: UpdateOptions = {},
  ): Promise<void> {
    const req = { version, whenIdle };
    await this.unary.send("/installation/update", req, updateReqZ, z.unknown());
  }

  /**
   * Installs the update that waits until nothing records now. The update stops the
   * Core, so the answer can be lost. The call then rejects with an error that Freighter
   * reports as lost, such as Unreachable or Interrupted, and the update goes on.
   * @throws {NotFoundError} if no update waits.
   * @throws {ValidationError} if the Core does not let this connection update it.
   */
  async resumeUpdate(): Promise<void> {
    await this.unary.send(
      "/installation/update/resume",
      undefined,
      z.void(),
      z.unknown(),
    );
  }

  /**
   * Cancels the update that waits until nothing records.
   * @throws {NotFoundError} if no update waits.
   * @throws {ValidationError} if the Core does not let this connection update it.
   */
  async cancelUpdate(): Promise<void> {
    await this.unary.send(
      "/installation/update/cancel",
      undefined,
      z.void(),
      z.unknown(),
    );
  }
}
