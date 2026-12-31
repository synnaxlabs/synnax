// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Prototype: the policies live in the memory of this page. No Core stores them.
import { useSyncExternalStore } from "react";

export interface Detail {
  every: number;
  aggregation: "average" | "decimate";
}

export interface Policy {
  id: string;
  /** The names of the Core that sends and of the one that receives. */
  from: string;
  to: string;
  /** The path of what goes. Null is the whole Core. */
  target: string | null;
  except: string[];
  detail: Detail;
}

/** What holds for everything that one Core sends to another. */
export interface Destination {
  start: "all" | "year" | "now";
  keepDeleted: boolean;
}

/** What a sending Core may do on the one that receives. */
export type Right = "write" | "view" | "none";

interface State {
  policies: Policy[];
  destinations: Record<string, Destination>;
  rights: Record<string, Right>;
  form: "labels" | "sentence";
}

export const EVERY_SAMPLE: Detail = { every: 1, aggregation: "decimate" };
export const DEFAULT_DESTINATION: Destination = { start: "all", keepDeleted: false };

let state: State = {
  policies: [
    {
      id: "1",
      from: "Engine",
      to: "Central",
      target: null,
      except: ["Hot fire campaign/Cameras"],
      detail: { every: 10, aggregation: "average" },
    },
    {
      id: "2",
      from: "Engine",
      to: "Central",
      target: "Hot fire campaign/Chamber",
      except: [],
      detail: EVERY_SAMPLE,
    },
    {
      id: "3",
      from: "Tanks",
      to: "Central",
      target: "Hot fire campaign/Tank farm",
      except: ["Hot fire campaign/Tank farm/Debug"],
      detail: { every: 100, aggregation: "average" },
    },
  ],
  destinations: {},
  rights: { Valves: "view" },
  form: "labels",
};
const listeners = new Set<() => void>();

export const change = (next: Partial<State>): void => {
  state = { ...state, ...next };
  listeners.forEach((l) => l());
};

export const read = (): State => state;

export const useStore = (): State =>
  useSyncExternalStore((l) => {
    listeners.add(l);
    return () => listeners.delete(l);
  }, read);

export const pairOf = (from: string, to: string): string => `${from} ${to}`;

let next = 10;
export const save = (policy: Omit<Policy, "id">): void => {
  const same = (p: Policy) =>
    p.from === policy.from && p.to === policy.to && p.target === policy.target;
  const old = state.policies.find(same);
  if (old != null)
    change({
      policies: state.policies.map((p) => (p === old ? { ...policy, id: old.id } : p)),
    });
  else change({ policies: [...state.policies, { ...policy, id: `${next++}` }] });
};

export const remove = (id: string): void =>
  change({ policies: state.policies.filter((p) => p.id !== id) });

export const nameDetail = ({ every, aggregation }: Detail): string => {
  if (every === 1) return "every sample";
  if (aggregation === "average") return `averages of ${every}`;
  return `one of ${every} samples`;
};

const last = (path: string): string => path.split("/").at(-1) ?? path;

export const nameTarget = (target: string | null): string =>
  target == null ? "Whole Core" : last(target);

export const nameList = (names: string[]): string =>
  names.length < 2
    ? names.join()
    : `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;

export const nameExcept = (except: string[]): string =>
  except.length === 0 ? "" : `except ${nameList(except.map(last))}`;

/** The policy as one sentence. */
export const describe = (
  { target, except, detail }: Pick<Policy, "target" | "except" | "detail">,
  from: string[],
  to: string,
): string => {
  const what = target == null ? "everything" : last(target);
  const out = except.length === 0 ? "" : `, ${nameExcept(except)}`;
  return `Copy ${what} from ${nameList(from)} to ${to}, as ${nameDetail(detail)}${out}.`;
};
