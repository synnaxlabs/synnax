// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type FileOptions,
  type FileTransport,
  HTTPStatusError,
  type UnaryClient,
} from "@synnaxlabs/freighter";
import { caseconv, errors } from "@synnaxlabs/x";

import { channel } from "@/channel";
import { type PlanChangedError, TooLargeError, ValidationError } from "@/errors";
import type { group } from "@/group";
import {
  applyRequestZ,
  type Change,
  type DeleteChange,
  type DeleteGroupsChange,
  type Effect,
  importApplyParamsZ,
  importPlanParamsZ,
  type MoveChannelsChange,
  type MoveGroupsChange,
  type Plan,
  planRequestZ,
  planZ,
  type RenameChannelChange,
  type RenameGroupChange,
  responseZ,
  type UngroupGroupsChange,
} from "@/impact/types.gen";
import { resource } from "@/resource";

/** A pick for the record of an entry of a plan. */
export interface Pick {
  /** record is the record of the entry. */
  record: resource.ID;
  /** effect is the pick for the record. */
  effect: Effect;
}

/** The picks of {@link Client.plan}. */
export interface PlanOptions {
  /** picks has at most one pick for each record. */
  picks?: Pick[];
}

/** The token and picks of {@link Client.apply}. A missing token skips the check. */
export interface ApplyOptions extends PlanOptions {
  /** token is the token of the plan that the caller saw. */
  token?: string;
}

/**
 * The most picks that the plan or apply of an import takes. The picks of an import go
 * in the URL of its upload, and the Core takes at most 100 kB of request headers.
 */
export const MAX_IMPORT_PICKS = 2_000;

/**
 * The largest file in bytes that the plan or apply of an import sends. The file is the
 * whole body of the request, and the Core takes the body that `RequestSizeLimit` of
 * Freighter's HTTP router (freighter/go/http/router.go) allows: 4 MiB by default.
 */
export const MAX_IMPORT_SIZE = 4 * 1024 * 1024;

const HTTP_PAYLOAD_TOO_LARGE = 413;

const tooLargeOf = (size: number): string =>
  `the file has ${size.toLocaleString("en-US")} bytes, and an import takes at most ` +
  `${MAX_IMPORT_SIZE.toLocaleString("en-US")}`;

/**
 * Returns what send returns, and throws a {@link TooLargeError} with message for the
 * Core's HTTP 413.
 */
const sizeChecked = async <T>(send: () => Promise<T>, message: string): Promise<T> => {
  try {
    return await send();
  } catch (e) {
    if (e instanceof HTTPStatusError && e.status === HTTP_PAYLOAD_TOO_LARGE)
      throw new TooLargeError(message, { cause: e });
    throw errors.fromUnknown(e);
  }
};

const TOO_LARGE_CHANGE = "the change is larger than the Core takes in one request";

const wirePicks = (picks: Pick[] = []): Record<string, Effect> => {
  const byRecord: Record<string, Effect> = {};
  for (const { record, effect } of picks) {
    const key = resource.idToString(record);
    if (key in byRecord) throw new ValidationError(`two picks for the record ${key}`);
    byRecord[key] = effect;
  }
  return byRecord;
};

/** The transports of a {@link Client}. */
export interface ClientConfig {
  /** unary sends plans, and retries one that does not reach the Core. */
  unary: UnaryClient;
  /** unaryNoRetry sends applies, so an apply makes one attempt. */
  unaryNoRetry: UnaryClient;
  /** file uploads the file of an import, which makes one attempt. */
  file: FileTransport;
}

const importPicks = (picks?: Pick[]): Record<string, Effect> => {
  if (picks != null && picks.length > MAX_IMPORT_PICKS)
    throw new ValidationError(
      `an import takes at most ${MAX_IMPORT_PICKS.toLocaleString("en-US")} picks, ` +
        `and this one has ${picks.length.toLocaleString("en-US")}`,
    );
  return wirePicks(picks);
};

/**
 * Lists every record that a change to records touches, such as a delete, a move, or a
 * rename, and carries the change out.
 */
export class Client {
  private readonly unary: UnaryClient;
  private readonly unaryNoRetry: UnaryClient;
  private readonly file: FileTransport;

  constructor({ unary, unaryNoRetry, file }: ClientConfig) {
    this.unary = unary;
    this.unaryNoRetry = unaryNoRetry;
    this.file = file;
  }

  /**
   * Returns the plan of every record that change touches with the picks of options: an
   * entry for each record, and the token that {@link Client.apply} checks. A delete
   * pick on a channel adds the records that hold it. Writes nothing. Throws a
   * {@link ValidationError} when two picks name one record, or an import has more than
   * {@link MAX_IMPORT_PICKS} picks, a {@link TooLargeError} when the file of an import
   * is larger than {@link MAX_IMPORT_SIZE} or the Core takes no request this large,
   * and an `AccessDeniedError` that names no record when the plan holds a record that
   * the caller cannot retrieve.
   */
  async plan(
    change: Change | ImportChange,
    { picks }: PlanOptions = {},
  ): Promise<Plan> {
    if (change.type === "import") {
      const { file, filename, parent, group } = change;
      const params = { filename, parent, group, picks: importPicks(picks) };
      return await this.upload("/impact/import/plan", file, {
        encoding: "JSON",
        params,
        paramsSchema: importPlanParamsZ,
      });
    }
    const res = await sizeChecked(
      async () =>
        await this.unary.send(
          "/impact/plan",
          { change, picks: wirePicks(picks) },
          planRequestZ,
          responseZ,
        ),
      TOO_LARGE_CHANGE,
    );
    return res.plan;
  }

  /**
   * Carries out change with the picks of options and returns the plan of the entries
   * that it applied. With a token, it throws a {@link PlanChangedError} before any
   * write when the plan is no longer the one that the token names. It makes one
   * attempt, so a caller waits for at most one request. Throws a
   * {@link ValidationError} when two picks name one record, or an import has more than
   * {@link MAX_IMPORT_PICKS} picks, a {@link TooLargeError} when the file of an import
   * is larger than {@link MAX_IMPORT_SIZE} or the Core takes no request this large,
   * and an `AccessDeniedError` that names no record, and writes nothing, when the plan
   * holds a record that the caller cannot retrieve.
   */
  async apply(
    change: Change | ImportChange,
    { token, picks }: ApplyOptions = {},
  ): Promise<Plan> {
    if (change.type === "import") {
      const { file, filename, parent, group } = change;
      const params = { filename, parent, group, token, picks: importPicks(picks) };
      return await this.upload("/impact/import/apply", file, {
        encoding: "JSON",
        params,
        paramsSchema: importApplyParamsZ,
      });
    }
    const res = await sizeChecked(
      async () =>
        await this.unaryNoRetry.send(
          "/impact/apply",
          { change, token, picks: wirePicks(picks) },
          applyRequestZ,
          responseZ,
        ),
      TOO_LARGE_CHANGE,
    );
    return res.plan;
  }

  /**
   * Uploads file to target with options and returns the plan of the response. It
   * sends no file larger than {@link MAX_IMPORT_SIZE}.
   */
  private async upload(
    target: string,
    file: Blob | Uint8Array<ArrayBuffer>,
    options: FileOptions,
  ): Promise<Plan> {
    const size = file instanceof Blob ? file.size : file.byteLength;
    if (size > MAX_IMPORT_SIZE) throw new TooLargeError(tooLargeOf(size));
    const res = await sizeChecked(
      async () => await this.file.upload(target, file, options, responseZ),
      tooLargeOf(size),
    );
    return res.plan;
  }
}

/** Returns the change that deletes the channels with keys. */
export const deleteChannels = (keys: channel.Key[]): DeleteChange => ({
  type: "delete",
  records: keys.map((key) => channel.resourceID(key)),
});

/**
 * Returns the change that deletes the channel folders with keys and the tombstones in
 * them.
 */
export const deleteGroups = (keys: group.Key[]): DeleteGroupsChange => ({
  type: "delete_groups",
  groups: keys,
});

/**
 * Returns the change that moves the channels, folders, and tombstones in the channel
 * folders with keys to their parents, then deletes the folders.
 */
export const ungroupGroups = (keys: group.Key[]): UngroupGroupsChange => ({
  type: "ungroup_groups",
  groups: keys,
});

/**
 * Returns the change that moves the channels with keys to the channel folder to, or out
 * of any folder when to is absent, and heals each tombstone at a new path.
 */
export const moveChannels = (
  keys: channel.Key[],
  to?: group.Key,
): MoveChannelsChange => ({
  type: "move_channels",
  channels: keys,
  group: to,
});

/**
 * Returns the change that renames the channel with key to name, and heals the tombstone
 * at its new path.
 */
export const renameChannel = (key: channel.Key, name: string): RenameChannelChange => ({
  type: "rename_channel",
  channel: key,
  name,
});

/** Returns the change that renames the channel folder with key to name. */
export const renameGroup = (key: group.Key, name: string): RenameGroupChange => ({
  type: "rename_group",
  group: key,
  name,
});

/**
 * Returns the change that moves the channel folders with keys into the channel folder
 * parent, or to the top when parent is absent.
 */
export const moveGroups = (
  keys: group.Key[],
  parent?: group.Key,
): MoveGroupsChange => ({
  type: "move_groups",
  groups: keys,
  parent,
});

/**
 * ImportChange imports a file. Its plan and apply upload the file as the body of the
 * request, so the Core takes every file that `client.imex.import` takes.
 */
export interface ImportChange {
  type: "import";
  /** file is the bytes of the file. The client sends it again for each request. */
  file: Blob | Uint8Array<ArrayBuffer>;
  /**
   * filename is the name of the file, which names the imported record when the file
   * holds no name.
   */
  filename: string;
  /** parent is the record to create the imported record under. */
  parent?: resource.ID;
  /** group is the group to put the imported record in. */
  group?: group.Key;
}

/** The options of {@link importFile}. */
export type ImportFileOptions = Omit<ImportChange, "type" | "file">;

/**
 * Returns the change that imports file, as `client.imex.import` does. Its plan holds
 * one entry for each raw channel key in the file: the entry of a live channel keeps the
 * link, or drops it when the file's type can drop a link, and shows the path of the
 * channel; the entry of a key of no channel drops the link, or detaches it for a task.
 */
export const importFile = (
  file: Blob | Uint8Array<ArrayBuffer>,
  { filename, parent, group }: ImportFileOptions,
): ImportChange => ({ type: "import", file, filename, parent, group });

/** Returns the plan as it is now, which error carries. */
export const planOf = (error: PlanChangedError): Plan =>
  planZ.parse(caseconv.snakeToCamel(JSON.parse(error.plan), { schema: planZ }));
