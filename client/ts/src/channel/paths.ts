// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Channel } from "@/channel/client";
import type { Key, Payload, RetrieveRequest, Where } from "@/channel/types.gen";
import { InternalError } from "@/errors";
import type { group } from "@/group";
import type { project } from "@/project";
import { query } from "@/query";

/** Joins the names on a path. Matches the separator of the Core. */
const SEPARATOR = ".";

/**
 * @returns whether the where, or a where inside it, filters by path or by the groups
 * under a group, so a folder move can change what it matches.
 */
const filtersFolders = (where?: Where): boolean =>
  where != null &&
  (where.path != null ||
    where.within != null ||
    where.and?.some(filtersFolders) === true ||
    where.or?.some(filtersFolders) === true ||
    filtersFolders(where.not));

interface Folder {
  name: string;
  /** The key of the group or the project that the folder sits in. */
  parent?: string;
}

const folderOf = ({ name, parent }: group.Group): Folder => ({
  name,
  parent: parent?.key,
});

export interface PathsConfig {
  /** The table of the channels. */
  channels: query.Table<Key, Channel>;
  /** The groups, whose table holds the folders on each path. */
  groups: group.Client;
  /** Receives the errors of the folder reads that no caller waits on. */
  onError: (error: Error) => void;
}

/**
 * Builds the path of a channel from its name and the cached folders, as the Core builds
 * it, so a rename or a move changes the path with no channel fetch.
 */
export class Paths {
  /**
   * Composes again the members of an answer with paths when their paths change, and
   * fetches again an answer that filters by folders when a channel folder changes.
   */
  readonly triggers: Array<query.Trigger<RetrieveRequest, Key>>;
  private readonly cfg: PathsConfig;
  /**
   * The name and parent of each channel folder that Paths has seen, so a set tells a
   * rename or a move apart from a write that keeps both.
   */
  private readonly folders = new Map<group.Key, Folder>();
  /** Counts the renames and moves of the folders that Paths has seen. */
  private moves = 0;
  /** Counts the moves and each change to a channel folder that Paths has not seen. */
  private pathMatches = 0;
  /**
   * The channels whose path the Core left absent, each with the folder it sat in then.
   * The Core leaves it absent when the caller cannot retrieve a folder on it.
   */
  private readonly hidden = new Map<Key, group.Key>();
  /**
   * The channels whose path the Core sent, each with the folder it sat in then. The
   * caller can lose access to a cached folder, so only these paths are known from the
   * cache.
   */
  private readonly sent = new Map<Key, group.Key>();
  /** Counts the changes to {@link hidden}. */
  private hides = 0;
  /** Receives the channels of each change to {@link hidden}. */
  private readonly hideHandlers = new Set<(keys: Set<Key>) => void>();
  /**
   * The reads of the folders above folders that are in flight. A write to a folder on
   * the chain of one makes it old. A new read would join its fetch, so it runs again.
   */
  private readonly reads = new Set<{ keys: group.Key[]; old: boolean }>();
  /** The cached channels of each name. */
  private readonly byName: query.LookupIndex<Key, Channel>;

  constructor(cfg: PathsConfig) {
    this.cfg = cfg;
    const { channels, groups } = cfg;
    this.byName = channels.index(new query.LookupIndex<Key, Channel>((ch) => ch.name));
    // A folder that the Core deletes holds nothing, so a delete changes no path. This
    // subscriber counts before the triggers' subscribers read the counts.
    groups.store.subscribe((event) => {
      if (event.variant === "delete") {
        this.folders.delete(event.key);
        return;
      }
      if (event.value.scope !== "channel") return;
      // A write makes a read old. A fetch does not, and the read's own results are one.
      if (event.origin !== "fetch") {
        const changed = new Set([event.key]);
        for (const r of this.reads)
          if (r.keys.some((key) => this.passes(key, changed))) r.old = true;
      }
      const before = this.folders.get(event.key);
      const after = folderOf(event.value);
      this.folders.set(event.key, after);
      // A folder that Paths has not seen is either new and empty, or one that a write
      // changed before the client read it. Only the second can change what a path
      // matches, and only through a folder that the client did not cache.
      if (before == null) {
        if (query.isChange(event)) this.pathMatches++;
        return;
      }
      if (before.name === after.name && before.parent === after.parent) return;
      this.moves++;
      this.pathMatches++;
    });
    channels.subscribe((event) => {
      if (event.variant !== "delete") return;
      this.hidden.delete(event.key);
      this.sent.delete(event.key);
    });
    const composed: query.Trigger<RetrieveRequest, Key> = {
      attach: (params, onEvent, members) => {
        if (params.includePath !== true) return () => {};
        let folders = new Set<group.Key>();
        let moved = new Set<Key>();
        let timer: ReturnType<typeof setTimeout> | undefined;
        // Runs once every write of a stream frame applies, since a frame can make a
        // folder and move a channel into it, and an answer admits a member after this
        // sees the member's write.
        const flush = (): void => {
          timer = undefined;
          const changed: Key[] = [];
          const lacking: Channel[] = [];
          let refetch = false;
          for (const key of members()) {
            const ch = channels.get(key);
            if (ch == null) continue;
            // An answer composes a member again for its own write, so only a folder
            // write marks it changed.
            const passes = this.passes(ch.group, folders);
            if (passes) changed.push(key);
            // Only the Core knows whether the caller can now retrieve each folder on a
            // path that it left absent.
            if (passes && this.hidden.get(key) === ch.group) {
              this.hidden.delete(key);
              refetch = true;
            } else if ((passes || moved.has(key)) && this.get(ch) == null)
              lacking.push(ch);
          }
          folders = new Set();
          moved = new Set();
          if (refetch) return onEvent("refetch");
          if (changed.length > 0) onEvent(changed);
          if (lacking.length > 0) this.complete(lacking, onEvent);
        };
        const schedule = (): void => {
          timer ??= setTimeout(flush, 0);
        };
        const offGroups = groups.store.subscribe((event) => {
          if (event.variant === "delete" || event.value.scope !== "channel") return;
          folders.add(event.key);
          schedule();
        });
        // The commit echo of this client's own move is a set again, so a move that the
        // Core had not applied when the answer fetched reads its folders after it.
        const offChannels = channels.subscribe((event) => {
          if (event.variant !== "set" || !query.isChange(event)) return;
          moved.add(event.key);
          schedule();
        });
        // A fetch for another answer can find that the Core now leaves a path absent,
        // or sends it again.
        const onHide = (keys: Set<Key>): void => {
          const hid = Array.from(members()).filter((key) => keys.has(key));
          if (hid.length > 0) onEvent(hid);
        };
        this.hideHandlers.add(onHide);
        // A trim drops a folder with no event, which would drop the path from the
        // answer.
        const offHold = groups.store.hold({
          held: () => {
            const held = new Set<group.Key>();
            for (const key of members()) {
              const g = channels.get(key)?.group;
              if (g == null) continue;
              for (const f of groups.getCachedChain(g).groups) held.add(f.key);
            }
            return held;
          },
        });
        return () => {
          clearTimeout(timer);
          offGroups();
          offChannels();
          offHold();
          this.hideHandlers.delete(onHide);
        };
      },
      version: () => this.moves + this.hides,
      contentOnly: true,
    };
    const filtered: query.Trigger<RetrieveRequest, Key> = {
      attach: (params, onEvent) => {
        if (!filtersFolders(params.where)) return () => {};
        let seen = this.pathMatches;
        return groups.store.subscribe(() => {
          if (this.pathMatches === seen) return;
          seen = this.pathMatches;
          onEvent("refetch");
        });
      },
      version: () => this.pathMatches,
    };
    this.triggers = [composed, filtered];
  }

  /**
   * @returns the path of the channel, or undefined when a folder on it is not cached or
   * the Core left it absent.
   */
  get(ch: Pick<Payload, "key" | "name" | "group">): string | undefined {
    if (ch.group == null) return ch.name;
    if (this.hidden.get(ch.key) === ch.group) return undefined;
    return this.build(ch);
  }

  /**
   * @returns whether the client knows the path of the channel: the Core left it absent,
   * or sent it for the channel's folder and the folders on it are cached.
   */
  known(ch: Pick<Payload, "key" | "name" | "group">): boolean {
    if (ch.group == null || this.hidden.get(ch.key) === ch.group) return true;
    return this.sent.get(ch.key) === ch.group && this.build(ch) != null;
  }

  /**
   * @returns the one cached channel whose known path is the text in NFC, from the top
   * of the Core-wide part or of the given project. It returns undefined when no cached
   * channel or more than one has that path, or when the path holds an edit that the
   * Core has not applied. With no project, it also returns undefined for a path that
   * starts in a project, since only the Core knows if another project holds it too.
   */
  at(text: string, unit?: project.Key): Channel | undefined {
    const path = text.normalize("NFC");
    let found: Channel | undefined;
    for (const ch of this.byName.get(path.slice(path.lastIndexOf(SEPARATOR) + 1))) {
      if (!this.known(ch) || this.get(ch) !== path) continue;
      const at = this.projectOf(ch);
      if (at != null && at !== unit) continue;
      if (found != null) return undefined;
      found = ch;
    }
    // The Core can still refuse the edit.
    return found == null || this.edited(found) ? undefined : found;
  }

  /** @returns the project at the top of which the known path of the channel starts. */
  private projectOf({ group: g }: Channel): project.Key | undefined {
    if (g == null) return undefined;
    const parent = this.cfg.groups.getCachedChain(g).groups.at(-1)?.parent;
    return parent?.type === "project" ? parent.key : undefined;
  }

  /**
   * @returns whether the channel, or a folder on its path, shows an edit that the Core
   * has not applied.
   */
  private edited(ch: Channel): boolean {
    for (const key of this.cfg.channels.overlaid()) if (key === ch.key) return true;
    const folders = new Set(this.cfg.groups.store.overlaid());
    if (ch.group == null || folders.size === 0) return false;
    return this.cfg.groups
      .getCachedChain(ch.group)
      .groups.some(({ key }) => folders.has(key));
  }

  /** Runs {@link fill} with no caller waiting, and reports a failed read. */
  fillInBackground(payloads: Payload[]): void {
    this.fill(payloads).catch((exc: unknown) => this.reportRead(exc));
  }

  /**
   * Reads the folders that the client lacks or holds old on each path that the Core
   * sent, and keeps each path that the Core left absent absent.
   */
  async fill(payloads: Payload[]): Promise<void> {
    const off = new Set<group.Key>();
    const hid = new Set<Key>();
    for (const p of payloads) {
      if (p.group == null) continue;
      if (p.path == null) {
        if (this.hidden.get(p.key) !== p.group) hid.add(p.key);
        this.hidden.set(p.key, p.group);
        this.sent.delete(p.key);
        continue;
      }
      this.sent.set(p.key, p.group);
      if (this.hidden.delete(p.key)) hid.add(p.key);
      if (this.build(p) !== p.path) off.add(p.group);
    }
    if (hid.size > 0) {
      this.hides++;
      this.hideHandlers.forEach((handle) => handle(hid));
    }
    if (off.size === 0) return;
    const { store } = this.cfg.groups;
    const keys = [...off];
    await this.read(keys, async () => {
      await Promise.all([
        store.retrieve(keys.filter((key) => !store.has(key))),
        this.cfg.groups.retrieve({ ancestorsOf: keys }),
      ]);
      // A cached folder on a path that still differs is old, as on a client with no
      // change stream.
      const old = new Set<group.Key>();
      for (const p of payloads)
        if (p.group != null && off.has(p.group) && this.build(p) !== p.path)
          old.add(p.group);
      if (old.size > 0) await store.retrieve([...old], { refresh: true });
    });
  }

  /** Runs a read of the folders above the keys until a run ends with it not old. */
  private async read(keys: group.Key[], run: () => Promise<unknown>): Promise<void> {
    const r = { keys, old: false };
    this.reads.add(r);
    try {
      do {
        r.old = false;
        await run();
      } while (r.old);
    } finally {
      this.reads.delete(r);
    }
  }

  private reading(key: group.Key): boolean {
    for (const { keys } of this.reads) if (keys.includes(key)) return true;
    return false;
  }

  private build({
    name,
    group: g,
  }: Pick<Payload, "name" | "group">): string | undefined {
    if (g == null) return name;
    const folders = this.cfg.groups.getCachedPath(g);
    return folders == null ? undefined : [...folders, name].join(SEPARATOR);
  }

  /** @returns whether the cached chain of folders up from start passes a folder. */
  private passes(start: group.Key | undefined, folders: Set<group.Key>): boolean {
    if (start == null || folders.size === 0) return false;
    return this.cfg.groups
      .getCachedChain(start)
      .groups.some(({ key }) => folders.has(key));
  }

  /**
   * Reads the folders above each channel whose folder is cached, and fetches the answer
   * again for a channel whose folder is not, since only the Core knows whether the
   * caller can retrieve it.
   */
  private complete(
    lacking: Channel[],
    onEvent: (result: Key[] | "refetch") => void,
  ): void {
    const keys = new Set<group.Key>();
    for (const { key, group: g } of lacking) {
      if (g == null || this.hidden.get(key) === g || this.reading(g)) continue;
      if (!this.cfg.groups.store.has(g)) return onEvent("refetch");
      keys.add(g);
    }
    if (keys.size === 0) return;
    const reads = [...keys];
    this.read(
      reads,
      async () => await this.cfg.groups.retrieve({ ancestorsOf: reads }),
    ).catch((exc: unknown) => this.reportRead(exc));
  }

  private reportRead(exc: unknown): void {
    // A later lookup or answer reads the folders again.
    if (query.isOffline(exc)) return;
    this.cfg.onError(
      new InternalError("recordLoad", {
        cause: new Error("failed to read the folders of channel paths", { cause: exc }),
        records: this.cfg.channels.name,
      }),
    );
  }
}
