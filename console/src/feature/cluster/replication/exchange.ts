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
import { deep, errors, type Size, strings, sync, TimeSpan } from "@synnaxlabs/x";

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

type Option = Pick<project.Project, "key" | "name">;

/** A project, or the Global tier, which has no key. */
type Holder = Pick<Option, "name"> & Partial<Pick<Option, "key">>;

const GLOBAL_TIER = "the Global channels";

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
  options: Option[];
  /** What holds copies of these channels there already. */
  holders: Holder[];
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

/** What a Core that sends says about the projects of a request. */
export interface Answered {
  request: Request;
  previews: replication.ProjectPreview[];
}

const retrieveAnswered = async (
  request: Request,
  asked: readonly Question[],
  picks: Picks,
): Promise<Answered> => {
  const picked = pickedFor(request, asked, picks);
  const { client } = request;
  const projects =
    picked.length === 0
      ? undefined
      : withPicks((await retrieveDestination(request)).projects, picked);
  const previews = await client.replication.previewProjects(ruleOf(request), projects);
  return { request, previews };
};

/** A question before the projects of the Core that gets the copies are read. */
type OpenQuestion = Omit<Question, "options" | "holders">;

/** A project that is gone needs none, as the question says it. */
const reasonOf = ({ to, first }: replication.ProjectPreview): string | undefined =>
  to.type === "gone" || first == null
    ? undefined
    : `\`${first.path}\`: ${first.reason}`;

/** @returns a question for each project that is gone or has a taken path. */
export const takenQuestions = ({ request, previews }: Answered): OpenQuestion[] =>
  previews
    .filter(({ to, taken }) => to.type === "gone" || taken > 0)
    .map((preview) => ({
      key: questionKey(request, preview.project),
      pair: request,
      project: preview.project,
      text: questionText(preview, request),
      reason: reasonOf(preview),
    }));

const targetName = (to: replication.ProjectTarget): string =>
  to.type === "existing" || to.type === "made" ? to.name : GLOBAL_TIER;

/**
 * @param senders - The Cores that send to one Core.
 * @param shared - The paths that several of them have, by their position.
 * @returns a question for each project that must move. The first Core keeps its paths.
 */
export const sharedQuestions = (
  senders: readonly Answered[],
  shared: readonly replication.SharedPaths[],
): OpenQuestion[] =>
  shared.flatMap(({ to, count, first, senders: positions }) => {
    const holders = positions.map((position) => senders[position]);
    const names = holders.map(({ request }) => request.from.name);
    return holders.slice(1).flatMap(({ request, previews }) =>
      previews
        .filter((preview) => deep.equal(preview.to, to))
        .map((preview) => ({
          key: questionKey(request, preview.project),
          pair: request,
          project: preview.project,
          text:
            `${strings.naturalLanguageJoin(names)} have ` +
            `${strings.count(count, "path")} in common in ${targetName(to)} on ` +
            `${request.to.name}. Choose another project there for ` +
            `${nameOf(preview)} on ${request.from.name}.`,
          reason:
            count === 1
              ? `Only one Core can send to \`${first}\`.`
              : `Only one Core can send to a path. The first one is \`${first}\`.`,
        })),
    );
  });

const retrieveShared = async (senders: Answered[]): Promise<OpenQuestion[]> =>
  sharedQuestions(
    senders,
    await replication.sharedPaths(
      senders.map(({ request, previews }) => ({
        client: request.client,
        rule: ruleOf(request),
        answers: previews,
      })),
    ),
  );

/** @returns what holds the copies of the given channels now. */
export const holdersOf = (
  sent: readonly Pick<channel.Channel, "key">[],
  copies: readonly Pick<channel.Channel, "origin" | "project">[],
  projects: readonly Option[],
): Holder[] => {
  const keys = new Set(sent.map(({ key }) => key));
  const holders = new Set(
    copies
      .filter(({ origin }) => origin != null && keys.has(origin.channel))
      .map(({ project }) => project),
  );
  const named = projects.filter(({ key }) => holders.has(key));
  return holders.has(undefined) ? [...named, { name: GLOBAL_TIER }] : named;
};

/** @returns what a pick does not do, or undefined when no copy is somewhere else. */
export const pickText = (
  { options, holders }: Pick<Question, "options" | "holders">,
  pick?: project.Key,
): string | undefined => {
  const picked = options.find(({ key }) => key === pick);
  const others = holders.filter(({ key }) => key !== pick);
  if (picked == null || others.length === 0) return undefined;
  const names = strings.naturalLanguageJoin(others.map(({ name }) => name));
  return `New copies go to ${picked.name}. Copies that are there already stay in ${names}.`;
};

/** Reads what a person needs to answer the questions about one pair of Cores. */
const withOptions = async (
  { client, from, to }: Pair,
  questions: readonly OpenQuestion[],
): Promise<Question[]> => {
  const [options = [], copies = []] = await Promise.all([
    to.client?.projects.retrieve({}),
    to.client?.channels.retrieve({ originCore: from.cluster ?? undefined }),
  ]);
  return await Promise.all(
    questions.map(async (question) => {
      const { project } = question;
      const sent = await client.channels.retrieve({
        where: project == null ? { global: true } : { projects: [project] },
      });
      return { ...question, options, holders: holdersOf(sent, copies, options) };
    }),
  );
};

export interface Check {
  questions: Question[];
  /** The Cores that gave no answer, so nobody knows if their paths are free. */
  unchecked: string[];
}

/**
 * Asks each Core that sends which paths are taken on the Core that gets the copies, and
 * then which ones several of them would take.
 */
export const check = async (
  requests: readonly Request[],
  asked: readonly Question[],
  picks: Picks,
): Promise<Check> => {
  const unchecked = new Set<string>();
  /** Reads in time, or notes the Cores that did not answer. */
  const read = async <T>(of: readonly Request[], answer: Promise<T>): Promise<T[]> => {
    const names = of.map(({ from }) => from.name);
    try {
      const inTime = await sync.withTimeout(
        answer,
        LIMIT,
        () => new Error(`no answer in time from ${names.join(", ")}`),
      );
      return [inTime];
    } catch (e) {
      console.error(errors.fromUnknown(e));
      names.forEach((name) => unchecked.add(name));
      return [];
    }
  };
  const answered = (
    await Promise.all(
      requests.map(async (r) => await read([r], retrieveAnswered(r, asked, picks))),
    )
  ).flat();
  const shared = await Promise.all(
    [...Map.groupBy(answered, ({ request }) => request.to.key).values()].map(
      async (senders) =>
        await read(
          senders.map(({ request }) => request),
          retrieveShared(senders),
        ),
    ),
  );
  // A project that must move for two reasons gets one question.
  const open = new Map(
    [...shared.flat(2), ...answered.flatMap(takenQuestions)].map((q) => [q.key, q]),
  );
  const pairs = Map.groupBy(open.values(), ({ pair }) => pair.key);
  const questions = await sync.withTimeout(
    Promise.all(
      [...pairs.values()].map(async (asked) => await withOptions(asked[0].pair, asked)),
    ),
    LIMIT,
    () => new Error("A Core did not say in time which projects it has"),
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
