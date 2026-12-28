// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Middleware } from "@reduxjs/toolkit";
import type { connection } from "@synnaxlabs/client";
import { TimeStamp } from "@synnaxlabs/x";
import { createContext, useContext, useSyncExternalStore } from "react";

/** A Core that the window works on. */
export interface Core {
  key: string;
  name: string;
  host: string;
  port: number;
}

// "Core A@127.0.0.1:9561,Core B@127.0.0.1:9562"
const parse = (raw: string | undefined): Core[] =>
  (raw ?? "")
    .split(",")
    .filter((part) => part.includes("@"))
    .map((part) => {
      const [name, address] = part.trim().split("@");
      const [host, port] = address.split(":");
      const key = name.toLowerCase().replaceAll(" ", "_");
      return { key, name, host, port: Number(port) };
    });

/** The Cores of the window. The first one is the Core that the person logs in to. */
export const CORES: Core[] = parse(import.meta.env.VITE_LINKED_CORES);

export const ENABLED = CORES.length > 1;

const HOME = CORES[0]?.key ?? "";

export const isHome = (key: string): boolean => key === HOME;

export const nameOf = (key: string): string =>
  CORES.find((core) => core.key === key)?.name ?? key;

/**
 * How the window shows several Cores: as today, with panels that each belong to a Core,
 * with a window that switches its Core, or with one list of the projects of every Core.
 */
export type Option = "today" | "panels" | "window" | "projects";

interface State {
  option: Option;
  /** The Core whose panel the window shows, and that its commands act on. */
  active: string;
  links: Record<string, Link>;
}

/** The state of the link from this window to a Core. */
export interface Link {
  variant: connection.Status["variant"];
  /** The key of the status that says how the link is. */
  statusKey?: string;
  /** Whether the Core answered since the window opened. */
  reached: boolean;
  /** When the link went away, while it is away. */
  lostAt?: TimeStamp;
}

const NO_LINK: Link = { variant: "loading", reached: false };

const OPTION_KEY = "linked-cores-option";
const OPTIONS: Option[] = ["today", "panels", "window", "projects"];

const storedOption = (): Option => {
  const stored = localStorage.getItem(OPTION_KEY);
  return OPTIONS.find((option) => option === stored) ?? "today";
};

let state: State = {
  option: ENABLED ? storedOption() : "today",
  active: HOME,
  links: {},
};
const listeners = new Set<() => void>();

const set = (next: Partial<State>): void => {
  state = { ...state, ...next };
  listeners.forEach((listener) => listener());
};

const subscribe = (listener: () => void): (() => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

export const useOption = (): Option =>
  useSyncExternalStore(subscribe, () => state.option);

export const setOption = (option: Option): void => {
  localStorage.setItem(OPTION_KEY, option);
  set({ option, active: option === "today" ? HOME : state.active });
};

export const useActive = (): string =>
  useSyncExternalStore(subscribe, () => state.active);

export const activate = (key: string): void => {
  if (state.option !== "today" && state.active !== key) set({ active: key });
};

/** The key of a status of a Core. The Core that a person logs in to keeps its keys. */
export const statusKey = (core: string, key: string): string =>
  isHome(core) ? key : `${key}:${core}`;

const isStatusOf = (core: string, key: string): boolean =>
  CORES.every((c) => isHome(c.key) || key.endsWith(`:${c.key}`) === (c.key === core));

interface ShownStatus {
  key: string;
  details?: unknown;
}

/**
 * Returns a check for the statuses that the window says by itself, because panels of
 * their Core are in front: the state of its link, and while that link is lost, each
 * command that did not reach the Core. Nothing passes while the window works on one
 * Core, as today.
 */
export const useIsShown = (): ((status: ShownStatus) => boolean) => {
  const { option, active, links } = useSyncExternalStore(subscribe, () => state);
  return ({ key, details }) => {
    if (option === "today" || !isStatusOf(active, key)) return false;
    const link = links[active];
    if (link?.statusKey != null && key === statusKey(active, link.statusKey))
      return true;
    const { unreachable } = (details ?? {}) as { unreachable?: boolean };
    return unreachable === true && link?.lostAt != null;
  };
};

const LINKED: connection.Status["variant"][] = ["success", "info", "warning"];

/** Whether the Core answers now. */
export const isLinked = ({ variant }: Link): boolean => LINKED.includes(variant);

export const useLink = (key: string): Link =>
  useSyncExternalStore(subscribe, () => state.links[key] ?? NO_LINK);

/** Which Cores answer now, by key. */
export const useLinked = (): Record<string, boolean> => {
  const { links } = useSyncExternalStore(subscribe, () => state);
  return Object.fromEntries(
    CORES.map(({ key }) => [key, isLinked(links[key] ?? NO_LINK)]),
  );
};

export const setLink = (
  key: string,
  variant: Link["variant"],
  statusKey: string,
): void => {
  const prev = state.links[key] ?? NO_LINK;
  if (prev.variant === variant && prev.statusKey === statusKey) return;
  const linked = LINKED.includes(variant);
  const reached = prev.reached || linked;
  const lostAt = linked || !reached ? undefined : (prev.lostAt ?? TimeStamp.now());
  set({ links: { ...state.links, [key]: { variant, statusKey, reached, lostAt } } });
};

const CoreContext = createContext(HOME);
CoreContext.displayName = "Linked.Core";

export { CoreContext };

/** The key of the Core that the calling component belongs to. */
export const useKey = (): string => useContext(CoreContext);

/**
 * The words that name the Core of the calling component in a sentence, such as
 * " on Core B". Empty while the window works on one Core, as today.
 */
export const useOnCore = (): string => {
  const key = useKey();
  return useOption() === "today" ? "" : ` on ${nameOf(key)}`;
};

/** The part of a toolbar that shows one of several Cores. */
export interface Group {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

const GroupContext = createContext<Group | null>(null);
GroupContext.displayName = "Linked.Group";

export { GroupContext };

/** The group of a Core that the calling part of a toolbar sits in, or null. */
export const useGroup = (): Group | null => useContext(GroupContext);

interface MinimalState {
  core: { selected?: string };
  project: { selected?: string };
}

const OPENS = ["panels/select", "panels/selectTab"];

// A person who selects a panel or a tab of a Core brings that Core to the front, and so
// does one who changes its project. A synchronizer names its window, and a person's
// select does not. The first project of a Core is not a change: the window picks it.
export const MIDDLEWARE: Middleware[] = ENABLED
  ? [
      (api) => (next) => (action) => {
        const { type, payload } = action as {
          type: string;
          payload?: { windowKey?: string };
        };
        const changes =
          type === "project/select" &&
          (api.getState() as MinimalState).project.selected != null;
        const byPerson =
          changes || (OPENS.includes(type) && payload?.windowKey == null);
        const result = next(action);
        const { selected } = (api.getState() as MinimalState).core;
        if (byPerson && selected != null) activate(selected);
        return result;
      },
    ]
  : [];
