// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileOptions, FileTransport, UnaryClient } from "@synnaxlabs/freighter";
import { caseconv } from "@synnaxlabs/x";

import { channel } from "@/channel";
import { type PlanChangedError, sizeChecked, ValidationError } from "@/errors";
import type { group } from "@/group";
import {
  applyRequestZ,
  type Change,
  type DeleteChange,
  type DeleteGroupsChange,
  type EditChannelChange,
  type EditGroupChange,
  type Effect,
  importApplyParamsZ,
  importPlanParamsZ,
  type MoveChannelsChange,
  type MoveGroupsChange,
  type MoveToTierChange,
  type Plan,
  planRequestZ,
  planZ,
  responseZ,
  type UngroupGroupsChange,
} from "@/impact/types.gen";
import { type Cached, sendAndWrite } from "@/impact/write";
import type { query } from "@/query";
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

const wirePicks = (picks: Pick[] = []): Record<string, Effect> => {
  const byRecord: Record<string, Effect> = {};
  for (const { record, effect } of picks) {
    const key = resource.idToString(record);
    if (key in byRecord) throw new ValidationError(`two picks for the record ${key}`);
    byRecord[key] = effect;
  }
  return byRecord;
};

/** The inputs of a {@link Client}. */
export interface ClientConfig {
  /** unary sends plans, and retries one that does not reach the Core. */
  unary: UnaryClient;
  /** unaryNoRetry sends applies, so an apply makes one attempt. */
  unaryNoRetry: UnaryClient;
  /** file uploads the file of an import, which makes one attempt. */
  file: FileTransport;
  /**
   * cached are the clients whose cached records an apply writes. Without them, the
   * cache learns of an apply only from the change stream.
   */
  cached?: Cached;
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
  private readonly cached?: Cached;

  constructor({ unary, unaryNoRetry, file, cached }: ClientConfig) {
    this.unary = unary;
    this.unaryNoRetry = unaryNoRetry;
    this.file = file;
    this.cached = cached;
  }

  /**
   * Returns the plan of every record that change touches with the picks of options: an
   * entry for each record, and the token that {@link Client.apply} checks. A delete
   * pick on a channel adds the records that hold it. Writes nothing. Throws a
   * {@link ValidationError} when two picks name one record, or an import has more than
   * {@link MAX_IMPORT_PICKS} picks, a `TooLargeError` when the request is larger
   * than Freighter's `REQUEST_SIZE_LIMIT`, before it sends it, or the Core or a proxy
   * on the way refuses it as too large, and an `AccessDeniedError` that names no record
   * when the plan holds a record that the caller cannot retrieve.
   */
  async plan(
    change: Change | ImportChange,
    { picks }: PlanOptions = {},
  ): Promise<Plan> {
    if (change.type === "import") {
      const { file, filename, parent, group, renameIfTaken } = change;
      const params = {
        filename,
        parent,
        group,
        renameIfTaken,
        picks: importPicks(picks),
      };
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
      "change",
    );
    return res.plan;
  }

  /**
   * Carries out change with the picks of options and returns the plan of the entries
   * that it applied. With a token, it throws a {@link PlanChangedError} before any
   * write when the plan is no longer the one that the token names. It makes one
   * attempt, with no retry, so a caller waits for at most one request, and an ungroup
   * first fetches each folder that it names and the cache does not hold. Throws a
   * {@link ValidationError} when two picks name one record, or an import has more than
   * {@link MAX_IMPORT_PICKS} picks, a `TooLargeError` when the request is larger
   * than Freighter's `REQUEST_SIZE_LIMIT`, before it sends it, or the Core or a proxy
   * on the way refuses it as too large, and an `AccessDeniedError` that names no
   * record, and writes nothing, when the plan holds a record that the caller cannot
   * retrieve. A pick for a record that the plan does not hold has no effect.
   *
   * Once apply resolves, the cached records that change and picks name show the change,
   * unless the change stream or this client wrote one of them while apply was in
   * flight. The cache keeps that write. A later change stream frame of an earlier
   * commit, such as the echo of a create, can also replace a record that the change
   * sets. When such a write is a change that the Core committed before this one, the
   * change stream brings this one after it. What the Core changes with the records,
   * such as the text of a calculation, and the record that an import makes reach the
   * cache through the change stream.
   */
  async apply(
    change: Change | ImportChange,
    { token, picks = [] }: ApplyOptions = {},
  ): Promise<Plan> {
    if (change.type === "import") {
      const { file, filename, parent, group, renameIfTaken } = change;
      const params = {
        filename,
        parent,
        group,
        renameIfTaken,
        token,
        picks: importPicks(picks),
      };
      return await this.upload("/impact/import/apply", file, {
        encoding: "JSON",
        params,
        paramsSchema: importApplyParamsZ,
      });
    }
    const req = { change, token, picks: wirePicks(picks) };
    const send = async (): Promise<Plan> => {
      const { plan } = await sizeChecked(
        async () =>
          await this.unaryNoRetry.send("/impact/apply", req, applyRequestZ, responseZ),
        "change",
      );
      return plan;
    };
    if (this.cached == null) return await send();
    return await sendAndWrite(this.cached, change, picks, send);
  }

  /** Uploads file to target with options and returns the plan of the response. */
  private async upload(
    target: string,
    file: Blob | Uint8Array<ArrayBuffer>,
    options: FileOptions,
  ): Promise<Plan> {
    const res = await sizeChecked(
      async () => await this.file.upload(target, file, options, responseZ),
      "file",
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

/** The edits that a change can make to a channel in one write. */
export interface ChannelEdits {
  /** handle is the new handle of the channel. */
  handle?: EditChannelChange["handle"];
  /**
   * name is the new name of the channel. An empty one removes it. Without a handle
   * beside it, a handle that comes from the name follows it.
   */
  name?: EditChannelChange["name"];
  /** description is the new description of the channel. An empty one removes it. */
  description?: EditChannelChange["description"];
  /** dataType is the new data type of the channel. */
  dataType?: EditChannelChange["dataType"];
}

/**
 * Returns the change that makes edits to the channel with key, and heals the tombstone
 * at its new path. When the Core refuses an edit, the channel keeps all its values.
 */
export const editChannel = (
  key: channel.Key,
  edits: ChannelEdits,
): EditChannelChange => ({ type: "edit_channel", channel: key, ...edits });

/** The edits that a change can make to a channel folder in one write. */
export interface GroupEdits {
  /** handle is the new handle of the folder. */
  handle?: EditGroupChange["handle"];
  /**
   * name is the new name of the folder. Without a handle beside it, a handle that comes
   * from the name follows it.
   */
  name?: EditGroupChange["name"];
}

/** Returns the change that makes edits to the channel folder with key. */
export const editGroup = (key: group.Key, edits: GroupEdits): EditGroupChange => ({
  type: "edit_group",
  group: key,
  ...edits,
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
 * Returns the change that moves channels and channel folders, each folder with every
 * channel and folder in it, to the top of project, or of the Global tier when project
 * is absent, and heals each tombstone at a new path. Its apply throws a
 * `CrossedLinkError` when the move leaves a link from one project to another, or from
 * a global record to a record of a project.
 */
export const moveToTier = ({
  channels = [],
  groups = [],
  project,
}: Partial<Omit<MoveToTierChange, "type">>): MoveToTierChange => ({
  type: "move_to_tier",
  channels,
  groups,
  project,
});

/**
 * ImportChange imports a file. Its plan and apply upload the file as the body of the
 * request, so the Core takes every file that `client.imex.import` takes.
 */
export interface ImportChange extends query.NameOptions {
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
  options: ImportFileOptions,
): ImportChange => ({ type: "import", file, ...options });

/** Returns the plan as it is now, which error carries. */
export const planOf = (error: PlanChangedError): Plan =>
  planZ.parse(caseconv.snakeToCamel(JSON.parse(error.plan), { schema: planZ }));
