// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { label, status } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/pluto";
import { TimeStamp } from "@synnaxlabs/x";

import { useAll } from "@/platform/origin/external";

// Stand-ins of the prototype. The first status has the shape that the status of a link
// gets: details `{link, state, version?}`, and its time says since when. The second one
// holds what this Core last heard from the other Core: its worst problem and the time
// of its newest copied value.
const PREFIX = "stand_";
const stateKey = (name: string): status.Key => `${PREFIX}state/${name}`;
const reportKey = (name: string): status.Key => `${PREFIX}report/${name}`;

/** @returns whether the status is a stand-in. It shows on its Core and in no toast. */
export const isStandIn = (key: status.Key): boolean => key.startsWith(PREFIX);

const PARTS = ["stand_1", "stand_2", "bench"];

/** Whether this Core reaches another one, or why it does not. */
export type LinkState = "connected" | "disconnected" | "shut_down";

/** The worst thing that is wrong with a Core. */
export interface Problem {
  variant: "warning" | "error";
  text: string;
  description?: string;
  since: TimeStamp;
}

/** When the disk of a Core fills up, at the pace of the last weeks. */
export interface Disk {
  full: TimeStamp;
  /** The free and the whole size, and the pace, as text. */
  size: string;
}

/** What this Core knows about another Core that copies its data to it. */
export interface Core {
  key: label.Key;
  name: string;
  /** The key of the link to the Core. */
  link?: string;
  state: LinkState;
  /** Since when the Core has its link state. */
  since: TimeStamp;
  /** The release of the Core at the last contact. */
  version?: string;
  problem?: Problem;
  /** The time of the newest value that was copied from the Core. */
  newest?: TimeStamp;
  /** Known only while the Core is connected: it changes while nobody looks. */
  disk?: Disk;
  /** The time of the newest backup of the Core. */
  backup?: TimeStamp;
}

interface StateDetails {
  link?: string;
  state?: LinkState;
  version?: string;
}

/** The details that a status carries, or none. */
const detailsOf = <T extends object>(state?: object): Partial<T> =>
  state != null && "details" in state ? (state.details ?? {}) : {};

/** @returns a test for the Core whose link has the given status. */
export const isLinkOf = (state: object): ((core: Core) => boolean) => {
  const { link } = detailsOf<StateDetails>(state);
  return (core) => link != null && core.link === link;
};

interface ReportDetails {
  release?: string;
  disk?: { full: string; size: string };
  backup?: string;
  newest?: string | null;
  problem?: (Omit<Problem, "since"> & { since: string }) | null;
}

const stampOf = (value?: string | null): TimeStamp | undefined =>
  value == null ? undefined : new TimeStamp(BigInt(value));

const diskOf = ({ disk }: ReportDetails): Disk | undefined =>
  disk && { ...disk, full: new TimeStamp(BigInt(disk.full)) };

const HERE = "central";

/** @returns this Core, with the same facts as the others. */
export const useHere = (): Core | undefined => {
  const { data: report } = Status.useResult({ key: reportKey(HERE) });
  if (report == null) return undefined;
  const details = detailsOf<ReportDetails>(report);
  return {
    key: HERE,
    name: report.name,
    state: "connected",
    since: report.time,
    version: details.release,
    disk: diskOf(details),
    backup: stampOf(details.backup),
  };
};

const problemOf = (
  state: status.Status,
  report: status.Status | undefined,
): Problem | undefined => {
  const { state: link } = detailsOf<StateDetails>(state);
  if (link === "disconnected")
    return { variant: "warning", text: state.message, since: state.time };
  // A Core that is off or out of reach cannot say what is wrong with it now.
  if (link !== "connected" || report == null) return undefined;
  const { problem } = detailsOf<ReportDetails>(report);
  if (problem == null) return undefined;
  return { ...problem, since: new TimeStamp(BigInt(problem.since)) };
};

/** @returns the Cores that copy their data to this one, those with a problem first. */
export const useCores = (): Core[] => {
  const labels = useAll();
  const { data: statuses = [] } = Status.useResultMultiple({
    keys: PARTS.flatMap((part) => [stateKey(part), reportKey(part)]),
  });
  const cores = PARTS.flatMap((part): Core[] => {
    const state = statuses.find(({ key }) => key === stateKey(part));
    const found = labels.find(({ name }) => name === state?.name);
    if (state == null || found == null) return [];
    const report = statuses.find(({ key }) => key === reportKey(part));
    const details = detailsOf<StateDetails>(state);
    const facts = detailsOf<ReportDetails>(report);
    return [
      {
        key: found.key,
        name: found.name,
        link: details.link,
        state: details.state ?? "disconnected",
        since: state.time,
        version: details.version,
        problem: problemOf(state, report),
        newest: stampOf(facts.newest),
        disk: details.state === "connected" ? diskOf(facts) : undefined,
        backup: stampOf(facts.backup),
      },
    ];
  });
  const rank = ({ problem }: Core): number =>
    problem == null ? 2 : problem.variant === "error" ? 0 : 1;
  return cores.sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));
};
