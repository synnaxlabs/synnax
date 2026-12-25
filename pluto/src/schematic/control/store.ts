// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, user } from "@synnaxlabs/client";
import { color, compare, control, observe, TimeSpan, xy } from "@synnaxlabs/x";

import { control as aetherControl } from "@/telem/control/aether";

/** Holder is who has control of a part. */
export interface Holder {
  key: string;
  /** colorKey files the color that a person picks for the holder. */
  colorKey: string;
  /** name is the person, or the automation. */
  name: string;
  /** person is true when a person sends the commands, from any schematic. */
  person: boolean;
  /** mine is true when this schematic is the holder. */
  mine: boolean;
  absolute: boolean;
  authority: control.Authority;
  /** color is undefined for this schematic until a person picks one. */
  color?: color.Color;
}

/** Snapshot is the control of one part. It keeps its identity while nothing changes. */
export interface Snapshot {
  holder: Holder | null;
  /** lost is true when another took the part from this schematic. */
  lost: boolean;
  /** changes counts the times that others changed who holds the part. */
  changes: number;
}

export const EMPTY: Snapshot = { holder: null, lost: false, changes: 0 };

/** Part is a symbol that sends commands. */
export interface Part {
  name: string;
  channels: channel.Key[];
}

export interface Item {
  key: string;
  name: string;
}

/** Group is the parts that one holder has, apart for absolute control. */
export interface Group {
  /** holder has the highest authority that it has on a part of the group. */
  holder: Holder;
  items: Item[];
}

/** Placement is where the icons that nobody placed draw. */
export interface Placement {
  /** scale keeps an icon large enough to click on a schematic that is zoomed out. */
  scale: number;
  /** spots holds the top left of each icon from the top left of its node. */
  spots: ReadonlyMap<string, xy.XY>;
}

export interface Config {
  /** picked holds the colors that a person picked, by the color key of the holder. */
  picked: Record<string, color.Color>;
  /** users holds the names of the users that this client may read. */
  users: ReadonlyMap<user.Key, string>;
}

const NOTICE = TimeSpan.seconds(3);

/** @returns whether a person at a schematic is behind a subject. */
const isPerson = ({ source }: control.Subject): boolean => source?.type === "schematic";

/** @returns the keys of the users behind the subjects that are people. */
export const userKeysOf = (states: aetherControl.HeldState[]): user.Key[] => {
  const keys = states.flatMap(({ subject }) =>
    isPerson(subject) && subject.owner?.type === "user" ? [subject.owner.key] : [],
  );
  return [...new Set(keys)].sort(compare.text);
};

const sameKeys = (a: ReadonlySet<string> | null, b: string[] | null): boolean =>
  a == null || b == null
    ? a === b
    : a.size === b.length && b.every((key) => a.has(key));

const samePlacement = (a: Placement, b: Placement): boolean =>
  a.scale === b.scale &&
  a.spots.size === b.spots.size &&
  [...b.spots].every(([key, at]) => {
    const prev = a.spots.get(key);
    return prev != null && xy.equals(prev, at);
  });

const sameHolder = (a: Holder | null, b: Holder | null): boolean => {
  if (a == null || b == null) return a === b;
  return (
    a.key === b.key &&
    a.name === b.name &&
    a.person === b.person &&
    a.mine === b.mine &&
    a.authority === b.authority &&
    (a.color == null || b.color == null
      ? a.color === b.color
      : color.equals(a.color, b.color))
  );
};

const sameGroups = (a: Group[], b: Group[]): boolean =>
  a.length === b.length &&
  a.every(
    ({ holder, items }, i) =>
      sameHolder(holder, b[i].holder) &&
      items.length === b[i].items.length &&
      items.every(({ key, name }, j) => {
        const other = b[i].items[j];
        return key === other.key && name === other.name;
      }),
  );

/**
 * Store joins the control of channels with the parts of one schematic that command
 * them. The icons, the legend, and the menu read it, so they always agree.
 */
export class Store {
  private config: Config = { picked: {}, users: new Map() };
  private states = new Map<channel.Key, aetherControl.HeldState>();
  /** shared holds the channels that writers of equal authority write together. */
  private shared: ReadonlySet<channel.Key> = new Set();
  private readonly parts = new Map<string, Part>();
  private readonly snapshots = new Map<string, Snapshot>();
  /** returned holds the parts this schematic gave up and still showed as its own. */
  private readonly returned = new Set<string>();
  private groups: Group[] = [];
  private notice: string | null = null;
  private noticeTimer?: ReturnType<typeof setTimeout>;
  private pointed: string | null = null;
  private focus: ReadonlySet<string> | null = null;
  private placement: Placement = { scale: 1, spots: new Map() };
  private scheduled = false;
  private readonly observer = new observe.Observer<void>();

  readonly subscribe = (onChange: () => void): (() => void) =>
    this.observer.onChange(onChange);

  get(part: string): Snapshot {
    return this.snapshots.get(part) ?? EMPTY;
  }

  readonly getGroups = (): Group[] => this.groups;

  /** @returns the part that answers a blocked command, or null. */
  readonly getNotice = (): string | null => this.notice;

  /** @returns the part whose icon is under the pointer, or null. */
  readonly getPointed = (): string | null => this.pointed;

  /** @returns the parts of the legend line under the pointer, or null. */
  readonly getFocus = (): ReadonlySet<string> | null => this.focus;

  readonly getScale = (): number => this.placement.scale;

  /** @returns where the icon of a part draws, and undefined before the first layout. */
  getSpot(part: string): xy.XY | undefined {
    return this.placement.spots.get(part);
  }

  has(part: string): boolean {
    return this.parts.has(part);
  }

  readonly getParts = (): string[] => [...this.parts.keys()];

  channelsOf(parts: string[]): channel.Key[] {
    return parts.flatMap((key) => this.parts.get(key)?.channels ?? []);
  }

  register(key: string, part: Part): () => void {
    this.parts.set(key, part);
    this.schedule();
    return () => {
      this.parts.delete(key);
      this.schedule();
    };
  }

  update(config: Config, states: aetherControl.HeldState[]): void {
    this.config = config;
    this.states = new Map(states.map((s) => [s.resource, s]));
    this.compute();
  }

  setShared(channels: Iterable<channel.Key>): void {
    this.shared = new Set(channels);
  }

  /** Marks every part as given up, so none that still shows as mine counts as a loss. */
  expectReturn(): void {
    for (const key of this.parts.keys())
      if (this.get(key).holder?.mine === true) this.returned.add(key);
  }

  /** Ends the loss of parts that a person saw, or of every part. */
  acknowledge(parts: Iterable<string> = this.snapshots.keys()): void {
    let changed = false;
    for (const key of [...parts]) {
      const snapshot = this.get(key);
      if (!snapshot.lost) continue;
      this.snapshots.set(key, { ...snapshot, lost: false });
      changed = true;
    }
    if (changed) this.observer.notify();
  }

  /** @returns whether the Core would drop a command to the part. */
  isBlocked(part: string): boolean {
    const channels = this.parts.get(part)?.channels ?? [];
    return channels.some((key) => {
      const state = this.states.get(key);
      if (state == null || state.mine) return false;
      if (state.authority === control.ZERO_AUTHORITY) return false;
      // On equal authority the first writer keeps a channel that is not shared.
      return this.shared.has(key)
        ? state.authority > state.ownAuthority
        : state.authority >= state.ownAuthority;
    });
  }

  /** Answers a blocked command at the icon of its part for a moment. */
  refuse(part: string): void {
    clearTimeout(this.noticeTimer);
    this.notice = part;
    this.observer.notify();
    this.noticeTimer = setTimeout(() => this.clearNotice(), NOTICE.milliseconds);
  }

  setPointed(part: string | null): void {
    if (this.pointed === part) return;
    this.pointed = part;
    // Two tooltips never show at once.
    if (part != null && this.notice !== part) this.clearNotice();
    this.observer.notify();
  }

  setFocus(parts: string[] | null): void {
    if (sameKeys(this.focus, parts)) return;
    this.focus = parts == null ? null : new Set(parts);
    if (parts != null) this.clearNotice();
    this.observer.notify();
  }

  setPlacement(next: Placement): void {
    const { spots } = this.placement;
    if (samePlacement(this.placement, next)) return;
    // A spot that stays keeps its identity, so only the icons that move draw again.
    const kept = [...next.spots].map(([key, at]): [string, xy.XY] => {
      const prev = spots.get(key);
      return [key, prev != null && xy.equals(prev, at) ? prev : at];
    });
    this.placement = { scale: next.scale, spots: new Map(kept) };
    this.observer.notify();
  }

  private clearNotice(): void {
    clearTimeout(this.noticeTimer);
    if (this.notice == null) return;
    this.notice = null;
    this.observer.notify();
  }

  /** Many parts mount at once, so their work happens once. */
  private schedule(): void {
    if (this.scheduled) return;
    this.scheduled = true;
    queueMicrotask(() => {
      this.scheduled = false;
      this.compute();
    });
  }

  private holderOf(channels: channel.Key[]): Holder | null {
    const { picked, users } = this.config;
    const states = channels.map((key) => {
      const state = this.states.get(key);
      // Zero authority gives the channel to anyone who wants it.
      return state?.authority === control.ZERO_AUTHORITY ? undefined : state;
    });
    // This schematic is the holder only when it holds every channel.
    const state = states.every((s) => s?.mine)
      ? states[0]
      : states.find((s) => s != null && !s.mine);
    if (state == null) return null;
    const { subject, authority, subjectColor, mine } = state;
    const { key, name, owner } = subject;
    const colorKey = aetherControl.colorKey(subject);
    const person = isPerson(subject);
    return {
      key,
      colorKey,
      // The name of a user that this client may not read is not known.
      name: (person && owner != null ? users.get(owner.key) : null) ?? name,
      person,
      mine,
      authority,
      absolute: authority === control.ABSOLUTE_AUTHORITY,
      color: picked[colorKey] ?? (mine ? undefined : subjectColor),
    };
  }

  /**
   * @returns whether another has a channel that this schematic still wants. It wants a
   * channel that it returned at zero authority.
   */
  private isTaken(channels: channel.Key[]): boolean {
    return channels.some((key) => {
      const state = this.states.get(key);
      return (
        state != null &&
        !state.mine &&
        state.authority > control.ZERO_AUTHORITY &&
        state.ownAuthority > control.ZERO_AUTHORITY
      );
    });
  }

  private compute(): void {
    let changed = false;
    for (const key of this.snapshots.keys())
      if (!this.parts.has(key)) {
        this.snapshots.delete(key);
        this.returned.delete(key);
        changed = true;
      }
    this.parts.forEach(({ channels }, key) => {
      const prev = this.snapshots.get(key);
      const holder = this.holderOf(channels);
      if (prev != null && sameHolder(prev.holder, holder)) return;
      changed = true;
      const moved = prev != null && prev.holder?.key !== holder?.key;
      const other = holder != null && !holder.mine;
      const returned = moved && this.returned.delete(key);
      const taken =
        moved && prev.holder?.mine === true && !returned && this.isTaken(channels);
      this.snapshots.set(key, {
        holder,
        lost: taken || (other && prev?.lost === true),
        changes: (prev?.changes ?? 0) + (moved && holder?.mine !== true ? 1 : 0),
      });
    });
    const groups = this.group();
    // A part can get another name with no change of its holder.
    if (!sameGroups(this.groups, groups)) {
      this.groups = groups;
      changed = true;
    }
    // The answer ends once a command would go out.
    if (this.notice != null && !this.isBlocked(this.notice)) this.clearNotice();
    else if (changed) this.observer.notify();
  }

  private group(): Group[] {
    const groups = new Map<string, Group>();
    this.parts.forEach(({ name }, key) => {
      const { holder } = this.get(key);
      if (holder == null) return;
      const id = `${holder.key} ${holder.absolute}`;
      const group = groups.get(id);
      if (group == null) {
        groups.set(id, { holder, items: [{ key, name }] });
        return;
      }
      group.items.push({ key, name });
      if (holder.authority > group.holder.authority) group.holder = holder;
    });
    return [...groups.values()].sort(({ holder: a }, { holder: b }) => {
      if (a.mine !== b.mine) return a.mine ? -1 : 1;
      if (a.key === b.key) return Number(a.absolute) - Number(b.absolute);
      return compare.text(a.name, b.name) || compare.text(a.key, b.key);
    });
  }
}
