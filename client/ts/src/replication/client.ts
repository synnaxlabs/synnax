// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, type CrudeTimeRange, TimeRange, uuid, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { link } from "@/link";
import { project } from "@/project";
import { policy } from "@/replication/policy";
import { RuleClient, type RuleClientConfig } from "@/replication/rules";
import {
  type Applied,
  appliedZ,
  type Destination,
  destinationZ,
  type PolicyKey,
  type Preview,
  previewZ,
  type ProjectPair,
  projectPairZ,
  type ProjectPaths,
  projectPathsZ,
  type ProjectPreview,
  projectPreviewZ,
  type Rule,
  ruleZ,
} from "@/replication/types.gen";

const appliedReqZ = z.object({ keys: channel.keyZ.array() });
const appliedResZ = z.object({ applied: appliedZ.array() });
const previewReqZ = z.object({ rule: ruleZ });
const previewProjectsReqZ = z.object({
  rule: ruleZ,
  projects: projectPairZ.array().optional(),
});
const previewProjectsResZ = z.object({ projects: projectPreviewZ.array() });
const previewPathsReqZ = z.object({
  rule: ruleZ,
  projects: project.keyZ.nullable().array(),
});
const previewPathsResZ = z.object({ projects: projectPathsZ.array() });
const retrieveDestinationsReqZ = z.object({
  links: link.keyZ.array().optional(),
  cluster: z.uuid().optional(),
});
const retrieveDestinationsResZ = z.object({ destinations: destinationZ.array() });
const setDestinationReqZ = z.object({ destination: destinationZ });
const copyAgainReqZ = z.object({ link: link.keyZ });
const readBackReqZ = z.object({
  link: link.keyZ,
  timeRange: TimeRange.z.optional(),
  incomplete: z.boolean(),
});

/** The options of {@link Client.readBack}. */
export interface ReadBackOptions {
  /** The time of the samples. Absent for all time. */
  timeRange?: CrudeTimeRange;
  /** Also brings back copies that did not always get every sample. False by default. */
  incomplete?: boolean;
}

const stopReadBackReqZ = z.object({ link: link.keyZ });
const emptyResZ = z.object({});

/** What a rule would copy. It needs `everything`, or at least one of `targets`. */
export interface PreviewInput extends Omit<z.input<typeof ruleZ>, "policy"> {
  /** The policy whose saved rule this one replaces. Absent for a new policy. */
  policy?: PolicyKey;
}

const parseRule = ({ policy = uuid.create(), ...rule }: PreviewInput): Rule =>
  zod.parse(ruleZ, { ...rule, policy }, { label: "replication rule" });

/** Selects the links whose destinations to read. */
export type RetrieveDestinationsParams = z.input<typeof retrieveDestinationsReqZ>;

/** What holds for all copies over a link. Each absent field takes its default. */
export type SetDestinationInput = z.input<typeof destinationZ>;

/** Config for {@link Client}. */
export interface ClientConfig extends RuleClientConfig {}

/**
 * Keeps copies of the channels of linked Cores. Reach it through `client.replication`.
 *
 * A policy on the Core that gets the copies says what it keeps of each linked Core. It
 * makes one rule on each Core that sends, and those rules decide what is copied. For
 * the rules of a Core that sends to this one, use the client that `client.links.open`
 * returns.
 */
export class Client {
  /** The client of the policies that say what this Core keeps of the linked Cores. */
  readonly policies: policy.Client;
  /** The client of the rules that say which channels go to which Core. */
  readonly rules: RuleClient;
  private readonly cfg: ClientConfig;

  constructor(cfg: ClientConfig) {
    this.cfg = cfg;
    this.policies = new policy.Client(cfg);
    this.rules = new RuleClient(cfg);
  }

  /**
   * Returns what a rule would copy, and what it would change. The rule takes the place
   * of the saved rule of its policy. Saves and copies nothing.
   * @throws {PathError} if the rule is not valid, or if its link or one of its targets
   * does not exist.
   * @throws {AccessDeniedError} if the caller may not read the link, or the samples
   * that the rule copies.
   */
  async preview(rule: PreviewInput): Promise<Preview> {
    return await this.cfg.unary.send(
      "/link/replication/rule/preview",
      { rule: parseRule(rule) },
      previewReqZ,
      previewZ,
    );
  }

  /**
   * Returns where on the other Core the copies of a rule would go: one entry for each
   * project of this Core with a channel that the rule copies, and how many paths there
   * are taken. It asks the other Core. Saves and copies nothing.
   * @param rule - The rule, as for {@link preview}.
   * @param projects - Takes the place of the projects picked for the link. Absent for
   * the picked ones.
   * @throws {PathError} if the rule is not valid, or if two entries of projects hold
   * the same project.
   * @throws {LinkDownError} if the link is down.
   * @throws {ValidationError} if the link leads back to this Core.
   * @throws {AccessDeniedError} if the caller may not read the link, or the samples
   * that the rule copies.
   */
  async previewProjects(
    rule: PreviewInput,
    projects?: ProjectPair[],
  ): Promise<ProjectPreview[]> {
    const res = await this.cfg.unary.send(
      "/link/replication/rule/preview_projects",
      { rule: parseRule(rule), projects },
      previewProjectsReqZ,
      previewProjectsResZ,
    );
    return res.projects;
  }

  /**
   * Returns the path of each channel that a rule would copy, for the given projects of
   * this Core. It does not ask the other Core. Saves and copies nothing.
   * @param rule - The rule, as for {@link preview}.
   * @param projects - The keys of the projects, with null for the Global tier.
   * @returns One entry for each of projects, in the same order.
   * @throws {PathError} if the rule is not valid.
   * @throws {AccessDeniedError} if the caller may not read the link, or the samples
   * that the rule copies.
   */
  async previewPaths(
    rule: PreviewInput,
    projects: (project.Key | null)[],
  ): Promise<ProjectPaths[]> {
    const res = await this.cfg.unary.send(
      "/link/replication/rule/preview_paths",
      { rule: parseRule(rule), projects },
      previewPathsReqZ,
      previewPathsResZ,
    );
    return res.projects;
  }

  /**
   * Returns what the rules of each link do with each channel: which rule copies it or
   * leaves it out, why no rule can copy it, or that no rule covers it. Links and rules
   * that the caller may not read are absent.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {AccessDeniedError} if the caller may not read a channel.
   */
  async applied(channels: channel.Key | channel.Key[]): Promise<Applied[]> {
    const { applied } = await this.cfg.unary.send(
      "/link/replication/rule/applied",
      { keys: array.toArray(channels) },
      appliedReqZ,
      appliedResZ,
    );
    return applied;
  }

  /**
   * Returns what holds for all copies over each link, with the defaults for a link with
   * nothing set. With no params, returns that of every link that the caller may read.
   * @param params.links - The keys of the links.
   * @param params.cluster - The cluster key of the Core that the links lead to, as of
   * their last contact.
   * @throws {AccessDeniedError} if the caller may not read one of the given links.
   */
  async retrieveDestinations(
    params: RetrieveDestinationsParams = {},
  ): Promise<Destination[]> {
    const { destinations } = await this.cfg.unary.send(
      "/link/replication/destination/retrieve",
      params,
      retrieveDestinationsReqZ,
      retrieveDestinationsResZ,
    );
    return destinations;
  }

  /**
   * Sets what holds for all copies over a link, in place of what the link has.
   * @throws {PathError} if the link does not exist, or if two entries hold the
   * same project.
   * @throws {AccessDeniedError} if the caller may not set it.
   */
  async setDestination(destination: SetDestinationInput): Promise<void> {
    await this.cfg.unary.send(
      "/link/replication/destination/set",
      { destination: destinationZ.parse(destination) },
      setDestinationReqZ,
      emptyResZ,
    );
  }

  /**
   * Makes the old data on the other Core what the rules of a link say now, for all that
   * this Core still has, also what a person deleted there. Where a rule copies less
   * detail now, this deletes the full samples there. What only the other Core still has
   * stays.
   * @throws {LinkDownError} if the link is down and only the other Core can tell which
   * Core it is.
   * @throws {ValidationError} if the link leads back to this Core, or if another link
   * copies to the same Core.
   * @throws {AccessDeniedError} if the caller may not update what holds for the link.
   */
  async copyAgain(link: link.Key): Promise<void> {
    await this.cfg.unary.send(
      "/link/replication/copy_again",
      { link },
      copyAgainReqZ,
      emptyResZ,
    );
  }

  /**
   * Starts to bring back the samples that the other Core holds a copy of and this Core
   * does not have. It needs no rule. The status of the copies shows how far it is.
   * @param link - The key of the link to the Core that holds the copies.
   * @param options.timeRange - The time of the samples. Absent for all time.
   * @param options.incomplete - Also brings back copies that did not always get every
   * sample, such as averages. False by default.
   * @throws {ValidationError} if the time range is empty, if the link leads back to
   * this Core, or if another link copies to the same Core.
   * @throws {LinkDownError} if the link is down and only the other Core can tell which
   * Core it is.
   * @throws {AccessDeniedError} if the caller may not update what holds for the link.
   */
  async readBack(
    link: link.Key,
    { timeRange, incomplete = false }: ReadBackOptions = {},
  ): Promise<void> {
    await this.cfg.unary.send(
      "/link/replication/read_back",
      { link, timeRange: timeRange && new TimeRange(timeRange), incomplete },
      readBackReqZ,
      emptyResZ,
    );
  }

  /**
   * Ends what {@link readBack} started, and makes the status forget which samples it
   * missed. The samples that came back stay. Does nothing without a read-back.
   * @throws {AccessDeniedError} if the caller may not update what holds for the link.
   */
  async stopReadBack(link: link.Key): Promise<void> {
    await this.cfg.unary.send(
      "/link/replication/stop_read_back",
      { link },
      stopReadBackReqZ,
      emptyResZ,
    );
  }
}
