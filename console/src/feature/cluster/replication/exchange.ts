// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type project,
  replication,
  type Synnax,
} from "@synnaxlabs/client";
import { deep, errors, type Size, sync, TimeSpan } from "@synnaxlabs/x";

import type { Choice } from "@/feature/cluster/replication/choice";
import type { OpenCore } from "@/feature/cluster/replication/Cores";
import type { Stored } from "@/feature/cluster/replication/draft";
import { createTree, type Item } from "@/feature/cluster/replication/tree";

/** What a Core can send, and the size of the saved data of each channel. */
export interface Contents {
  tree: Item[];
  sizes: ReadonlyMap<channel.Key, Size>;
}

/**
 * Reads what a Core can send. It leaves out virtual channels, which store nothing, and
 * copies, which only the Core that they come from sends.
 */
export const retrieveContents = async (
  client: Synnax,
  cluster: string,
): Promise<Contents> => {
  const [channels, folders, projects, { channels: sizes }] = await Promise.all([
    client.channels.retrieve({ where: { virtual: false } }),
    client.groups.retrieve({ where: { scope: { eq: "channel" } } }),
    client.projects.retrieve({}),
    client.diskUsage(),
  ]);
  return {
    tree: createTree({
      channels: channels.filter(
        ({ origin }) => origin == null || origin.core === cluster,
      ),
      folders,
      projects,
    }),
    sizes: new Map(sizes.map(({ key, size }) => [key, size])),
  };
};

/** A Core that sends and one that gets the copies. */
export interface Pair {
  key: string;
  from: OpenCore;
  to: OpenCore;
  /** The client of the Core that sends. */
  client: Synnax;
  /** The key of the link from the one to the other, on the Core that sends. */
  link: string;
  choice: Choice;
}

/** What the sender would do for a policy. */
export interface Request extends Pair {
  samples: replication.Samples;
  /** The policy that changes. Absent for a new one. */
  policy?: replication.policy.Key;
}

const ruleOf = ({
  link,
  choice,
  samples,
  policy,
}: Request): replication.PreviewInput => ({
  link,
  ...choice,
  samples,
  policy,
});

export const retrievePreview = async (request: Request): Promise<replication.Preview> =>
  await request.client.replication.preview(ruleOf(request));

/** A project whose channels cannot go where they should until a person picks one. */
export interface Question {
  key: string;
  pair: Pair;
  /** The project on the Core that sends. Absent for the Global tier. */
  project?: project.Key;
  /** What happens, in a sentence. */
  text: string;
  /** Why, and what else a person can do. */
  reason?: string;
  /** The projects of the Core that gets the copies. */
  options: Pick<project.Project, "key" | "name">[];
}

/** The projects that a person picked, by the key of the question. */
export type Picks = Readonly<Record<string, project.Key>>;

/** How long a save waits for the other Cores to say which paths are taken. */
const LIMIT = TimeSpan.seconds(4);

const nameOf = ({ project, name }: replication.ProjectPreview): string =>
  project == null ? "Global channels" : name;

const questionText = (preview: replication.ProjectPreview, pair: Pair): string => {
  const { to, taken, channels } = preview;
  const there = pair.to.name;
  if (to.type === "gone")
    return (
      `The project chosen for ${nameOf(preview)} no longer exists on ${there}, or ` +
      `${there} does not show it to ${pair.from.name}. Choose another project.`
    );
  const some = `${taken.toLocaleString()} of ${channels.toLocaleString()} channels`;
  return (
    `${some} of ${nameOf(preview)} on ${pair.from.name} cannot have their path on ` +
    `${there}. Choose another project there.`
  );
};

interface PickedPair extends replication.ProjectPair {}

/** Puts the picks over the projects that were picked for the link before. */
const withPicks = (
  before: readonly replication.ProjectPair[],
  picked: readonly PickedPair[],
): replication.ProjectPair[] => [
  ...before.filter(({ project }) => !picked.some((p) => p.project === project)),
  ...picked,
];

const questionKey = (pair: Pair, project?: project.Key): string =>
  `${pair.key}/${project ?? "global"}`;

const retrieveDestination = async ({
  client,
  link,
}: Pair): Promise<replication.Destination> => {
  const [destination] = await client.replication.retrieveDestinations({
    links: [link],
  });
  return destination;
};

/** What a person picked for one pair of Cores, by the questions that were asked. */
export const pickedFor = (
  pair: Pair,
  asked: readonly Question[],
  picks: Picks,
): PickedPair[] =>
  asked.flatMap(({ key, pair: of, project }) =>
    of.key === pair.key && key in picks ? [{ project, there: picks[key] }] : [],
  );

const checkPair = async (
  request: Request,
  asked: readonly Question[],
  picks: Picks,
): Promise<Question[]> => {
  const picked = pickedFor(request, asked, picks);
  const { client } = request;
  const projects =
    picked.length === 0
      ? undefined
      : withPicks((await retrieveDestination(request)).projects, picked);
  const previews = await client.replication.previewProjects(ruleOf(request), projects);
  const blocked = previews.filter(({ to, taken }) => to.type === "gone" || taken > 0);
  if (blocked.length === 0) return [];
  const options = (await request.to.client?.projects.retrieve({})) ?? [];
  return blocked.map((preview) => ({
    key: questionKey(request, preview.project),
    pair: request,
    project: preview.project,
    text: questionText(preview, request),
    reason: preview.first && `\`${preview.first.path}\`: ${preview.first.reason}`,
    options,
  }));
};

export interface Check {
  questions: Question[];
  /** The Cores that gave no answer, so nobody knows if their paths are free. */
  unchecked: string[];
}

/** Asks each Core that sends which paths are taken on the Core that gets the copies. */
export const check = async (
  requests: readonly Request[],
  asked: readonly Question[],
  picks: Picks,
): Promise<Check> => {
  const unchecked = new Set<string>();
  const questions = await Promise.all(
    requests.map(async (request) => {
      try {
        return await sync.withTimeout(
          checkPair(request, asked, picks),
          LIMIT,
          () => new Error(`${request.from.name} did not answer`),
        );
      } catch (e) {
        console.error(errors.fromUnknown(e));
        unchecked.add(request.from.name);
        return [];
      }
    }),
  );
  return { questions: questions.flat(), unchecked: [...unchecked] };
};

/** Stores the picks of a pair of Cores, and keeps what else its link has. */
export const savePicks = async (
  pair: Pair,
  picked: readonly PickedPair[],
): Promise<void> => {
  if (picked.length === 0) return;
  // Read just before, as the save replaces all that holds for the link.
  const destination = await retrieveDestination(pair);
  await pair.client.replication.setDestination({
    ...destination,
    projects: withPicks(destination.projects, picked),
  });
};

/**
 * Makes a policy on a Core, or changes the given one.
 * @param before - The policy as it was when a person began to change it.
 */
export const savePolicy = async (
  client: Synnax,
  { every, cores }: Stored,
  samples: replication.Samples,
  before?: replication.policy.Policy,
): Promise<void> => {
  const { policies } = client.replication;
  if (before == null) {
    await policies.create({ every, cores, samples });
    return;
  }
  const { set } = replication.policy;
  const actions: replication.policy.Action[] = [];
  // What is copied goes whole. With only the changed part, two people who save at once
  // could make a mix that nobody chose.
  if (every !== before.every || !deep.equal(cores, before.cores))
    actions.push(
      set({ path: ["every"], value: every }),
      set({ path: ["cores"], value: cores }),
    );
  if (!deep.equal(samples, before.samples))
    actions.push(set({ path: ["samples"], value: samples }));
  if (actions.length > 0) await policies.dispatch(before.key, actions);
};
