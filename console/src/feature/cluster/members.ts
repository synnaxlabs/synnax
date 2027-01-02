// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AccessDeniedError,
  link,
  type metrics,
  type status,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { errors, map, sync, TimeSpan, type TimeStamp } from "@synnaxlabs/x";

import { CoreLink } from "@/platform/core-link";

/**
 * Whether a Core or a link works. "silent" is a Core that does not answer over a link
 * that is up, and "unknown" is anything while this Core itself is out of reach.
 */
export type State = link.State | "silent" | "unknown";

const MESSAGES: Record<State, string> = {
  connected: "Connected",
  connecting: "Connecting",
  disconnected: "Not connected",
  shut_down: "Shut down",
  other_release: "Another release",
  silent: "No answer",
  unknown: "Unknown",
};

/** @returns whether a person must look at a Core or a link in this state. */
export const isBroken = (state: State): boolean =>
  state === "disconnected" || state === "silent";

/** The time that a message takes to the other Core and back, by the key of the link. */
export type Delays = Readonly<Record<link.Key, TimeSpan>>;

/** What a Core says about itself. */
export interface Report {
  /** Its own links. */
  links: link.Link[];
  /** The status of each of its tasks that failed. */
  failed: status.Status[];
  /** Absent for a person who may not read it. */
  load?: metrics.Load;
  /** The delay of each of its links that is up. */
  delays: Delays;
  /** The status of the backups that it keeps, by the key of the link. */
  backups: Readonly<Record<link.Key, BackupStatus>>;
}

/** How the backups of a linked Core go. */
export type BackupStatus = status.Status<typeof link.backup.statusDetailsZ>;

/** Backups of a Core that another one keeps. */
export interface Kept {
  /** The Core that keeps them. */
  on: { key: string; name: string };
  /** The key of the link there that makes them. */
  link: link.Key;
  backups: link.Backups;
  /** Absent until that Core has looked at them. */
  status?: BackupStatus;
}

/** What the page knows of a Core after it asked. */
export interface Reading {
  /** The last answer, also while the Core is away, or null before the first one. */
  report: Report | null;
  /** Why the Core does not answer now, or null when it does. */
  error: Error | null;
}

/** The key of the Core that the Console is connected to. No link leads to it. */
export const HERE = "here";

/** A Core in the picture. */
export interface Member {
  /** The key of the link that leads to it, or `here` for this Core. */
  key: string;
  /** The key of its cluster. Absent until this Core has reached it once. */
  cluster?: string;
  name: string;
  state: State;
  /** What the state is, in words for a person. */
  message: string;
  /** Why it is in this state, and what to do. */
  description?: string;
  /** When it went away. */
  since?: TimeStamp;
  version?: string;
  address?: string;
  failed: status.Status[];
  /** Absent while the Core does not say it. */
  load?: metrics.Load;
  /** The backups of it that the Cores in the picture keep, those of this Core first. */
  kept: Kept[];
}

/** The link between two Cores. */
export interface Pair {
  key: string;
  /** The keys of the two Cores. */
  ends: [string, string];
  state: State;
  message: string;
  description?: string;
  /** Absent while no Core says it. */
  delay?: TimeSpan;
}

export interface Cluster {
  members: Member[];
  pairs: Pair[];
}

/** A busy link is slow at times, and that is no problem that a person must see. */
const LIMIT = TimeSpan.seconds(4);

/** A Core that refuses a read has answered, and there is nothing to show from it. */
const readAllowed = async <T, F>(read: Promise<T>, refused: F): Promise<T | F> => {
  try {
    return await read;
  } catch (e) {
    if (AccessDeniedError.matches(e)) return refused;
    throw errors.fromUnknown(e);
  }
};

/** Reads the links of a Core, and how the backups go that it keeps over them. */
const retrieveLinks = async (
  client: Synnax,
): Promise<Pick<Report, "links" | "backups">> => {
  const links = await readAllowed(client.links.retrieve({ includeStatus: true }), []);
  const keys = links
    .filter((l) => l.backups != null)
    .map((l) => `${CoreLink.BACKUP_KEY_PREFIX}${l.key}`);
  if (keys.length === 0) return { links, backups: {} };
  const statuses = await readAllowed(
    client.statuses.retrieve({ where: { key: { in: keys } } }),
    [],
  );
  const backups: Record<link.Key, BackupStatus> = {};
  statuses.forEach((s) => {
    const details = link.backup.statusDetailsZ.parse("details" in s ? s.details : null);
    backups[details.link] = { ...s, details };
  });
  return { links, backups };
};

/**
 * Reads the links and how their backups go, the failed tasks, and the load of a Core.
 * @throws if the Core does not answer within four seconds.
 */
export const retrieveReport = async (client: Synnax): Promise<Report> => {
  const reads = Promise.all([
    retrieveLinks(client),
    readAllowed(client.statuses.retrieve({ where: { variant: { eq: "error" } } }), []),
    readAllowed(client.metrics.retrieveLoad(), undefined),
    client.links.retrieveTraffic(),
  ]);
  const [linked, statuses, load, traffic] = await sync.withTimeout(
    reads,
    LIMIT,
    () => new Error(`The Core did not answer within ${LIMIT.toString()}.`),
  );
  return {
    ...linked,
    failed: statuses.filter(({ owner }) => owner?.type === task.TYPE_RESOURCE_ID.type),
    load,
    delays: Object.fromEntries(traffic.map(({ link, delay }) => [link, delay])),
  };
};

/** Whether the other Core went away, so that the time of its status says since when. */
const isAway = (state: State): boolean =>
  state === "disconnected" || state === "shut_down";

interface Condition extends Pick<Member, "state" | "message" | "description"> {}

const UNKNOWN: Condition = { state: "unknown", message: MESSAGES.unknown };

const conditionOf = ({ status }: link.Link): Condition => {
  if (status == null) return { state: "connecting", message: MESSAGES.connecting };
  const { details, message, description } = status;
  return { state: details.state, message, description };
};

/** Whether a link is connected now. */
export const isUp = ({ status }: link.Link): boolean =>
  status?.details.state === "connected";

const addressOf = ({ route }: link.Link): string | undefined => {
  if (route.type !== "dial") return undefined;
  const { host, port } = route.address;
  return port == null ? host : `${host}:${port}`;
};

const memberOf = (l: link.Link, reading?: Reading): Member => {
  const condition = conditionOf(l);
  const isSilent = condition.state === "connected" && reading?.error != null;
  const answer = isUp(l) && !isSilent ? reading?.report : undefined;
  return {
    key: l.key,
    cluster: l.status?.details.cluster,
    name: l.name,
    ...condition,
    ...(isSilent && {
      state: "silent",
      message: MESSAGES.silent,
      description: reading.error?.message,
    }),
    since: isAway(condition.state) ? l.status?.time : undefined,
    version: l.status?.details.version,
    address: addressOf(l),
    failed: answer?.failed ?? [],
    load: answer?.load,
    kept: [],
  };
};

/** The state that matters more comes first when the two ends of a link disagree. */
const WORST: State[] = [
  "disconnected",
  "silent",
  "shut_down",
  "other_release",
  "connecting",
  "connected",
  "unknown",
];

const pairKey = (a: string, b: string): string => [a, b].sort().join("/");

export interface CreateClusterParams {
  here: Pick<Member, "cluster" | "name" | "version">;
  /** What this Core answered. */
  reading: Reading;
  /** Whether the Console reaches this Core now. */
  isConnected: boolean;
  /** The links of this Core. */
  links: link.Link[];
  /** What each linked Core answered, by the key of its link. */
  readings: Record<link.Key, Reading>;
}

/** Two links can lead to one Core, which the picture shows once. */
const uniqueByCluster = (links: link.Link[]): link.Link[] => {
  const seen = new Set<string>();
  // The link that works speaks for its Core.
  const sorted = links.toSorted(
    (a, b) => Number(isUp(b)) - Number(isUp(a)) || (a.key < b.key ? -1 : 1),
  );
  return sorted.filter(({ status }) => {
    const cluster = status?.details.cluster;
    if (cluster == null) return true;
    if (seen.has(cluster)) return false;
    seen.add(cluster);
    return true;
  });
};

/** Collects the backups that each Core keeps of the others, by the key of the other. */
const collectKept = (
  members: Member[],
  reports: Map<string, Pick<Report, "links" | "backups">>,
  keyOf: (l: link.Link) => string | undefined,
): Map<string, Kept[]> => {
  const all = new Map<string, Kept[]>();
  members.forEach(({ key: on, name }) => {
    const report = reports.get(on);
    report?.links.forEach((l) => {
      const of = keyOf(l);
      if (l.backups == null || of == null || of === on) return;
      map
        .getOrInsert(all, of, () => [])
        .push({
          on: { key: on, name },
          link: l.key,
          backups: l.backups,
          status: report.backups[l.key],
        });
    });
  });
  return all;
};

/** Puts together every linked Core, and every link that one of them reports. */
export const createCluster = ({
  here,
  reading,
  isConnected,
  links: all,
  readings,
}: CreateClusterParams): Cluster => {
  const links = uniqueByCluster(all);
  const answer = reading.error == null ? reading.report : null;
  const members: Member[] = [
    {
      ...here,
      key: HERE,
      state: "connected",
      message: MESSAGES.connected,
      failed: answer?.failed ?? [],
      load: answer?.load,
      kept: [],
    },
    ...links.map((l) => memberOf(l, readings[l.key])),
  ];
  const pairs = new Map<string, Pair>();
  links.forEach((l) =>
    pairs.set(l.key, {
      key: l.key,
      ends: [HERE, l.key],
      ...conditionOf(l),
      delay: isUp(l) ? answer?.delays[l.key] : undefined,
    }),
  );
  // A Core knows another one only by its cluster, and by no key that this Core has.
  const byCluster = new Map<string, string>();
  links.forEach(({ key, status }) => {
    const cluster = status?.details.cluster;
    if (cluster != null) byCluster.set(cluster, key);
  });
  const states = new Map(members.map(({ key, state }) => [key, state]));
  links.forEach(({ key: from }) =>
    // One working link is enough. Only the two ends can disagree.
    uniqueByCluster(readings[from]?.report?.links ?? []).forEach((l) => {
      const cluster = l.status?.details.cluster;
      const to = cluster == null ? undefined : byCluster.get(cluster);
      if (to == null || to === from) return;
      const key = pairKey(from, to);
      // A Core that is away keeps its links, so that the picture stays as it is.
      const condition = states.get(from) === "connected" ? conditionOf(l) : UNKNOWN;
      const other = pairs.get(key);
      const isWorse =
        other == null || WORST.indexOf(condition.state) < WORST.indexOf(other.state);
      const { state, message, description } = isWorse ? condition : other;
      // Both ends measure the delay, and one answer is enough.
      const delay = other?.delay ?? readings[from]?.report?.delays[l.key];
      pairs.set(key, {
        key,
        ends: from < to ? [from, to] : [to, from],
        state,
        message,
        description,
        delay: state === "connected" ? delay : undefined,
      });
    }),
  );
  // The time of the last backup stays true while a Core does not answer.
  const reports = new Map<string, Pick<Report, "links" | "backups">>([
    [HERE, { links: all, backups: reading.report?.backups ?? {} }],
  ]);
  members.forEach(({ key }) => {
    const report = readings[key]?.report;
    if (report != null) reports.set(key, report);
  });
  // A link that never connected knows no cluster, and only its own Core can name it.
  const kept = collectKept(members, reports, ({ key, status }) => {
    const cluster = status?.details.cluster;
    if (cluster == null) return states.has(key) ? key : undefined;
    return cluster === here.cluster ? HERE : byCluster.get(cluster);
  });
  if (isConnected)
    return {
      members: members.map((m) => ({ ...m, kept: kept.get(m.key) ?? [] })),
      pairs: [...pairs.values()],
    };
  return {
    members: members.map(({ key, cluster, name, version, address }) => ({
      key,
      cluster,
      name,
      version,
      address,
      failed: [],
      kept: [],
      ...UNKNOWN,
    })),
    pairs: [...pairs.values()].map(({ key, ends }) => ({ key, ends, ...UNKNOWN })),
  };
};
