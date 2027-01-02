// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link, replication, resource, status } from "@synnaxlabs/client";
import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  type Core,
  createLines,
  isBroken,
  missingTexts,
  namedIn,
  stateText,
  type Status,
} from "@/feature/cluster/replication/lines";

const PUMPS = "11111111-1111-4111-8111-111111111111";
const TANKS = "22222222-2222-4222-8222-222222222222";
const HALL = "33333333-3333-4333-8333-333333333333";
const POLICY = "44444444-4444-4444-8444-444444444444";

const statusOf = (
  key: string,
  variant: status.Variant,
  message: string,
  details?: unknown,
): Status => ({
  key,
  name: "",
  variant,
  message,
  description: "",
  labels: [],
  time: TimeStamp.now(),
  details,
});

/** A link of one Core to another, whose key says from where to where. */
const linkTo = (
  key: string,
  cluster: string,
  name: string,
  state: link.State = "connected",
): link.Link => ({
  key,
  handle: key,
  name,
  route: { type: "answer", user: POLICY },
  secret: POLICY,
  status: {
    ...statusOf(key, state === "connected" ? "success" : "error", "Not connected"),
    details: { link: key, state, cluster },
  },
});

const policyOf = (
  policy: Partial<replication.policy.Policy>,
): replication.policy.Policy => ({
  key: POLICY,
  saved: TimeStamp.now(),
  every: false,
  cores: [],
  samples: { type: "all" },
  ...policy,
});

const source = (
  core: string,
  targets: resource.ID[],
  except: resource.ID[] = [],
): replication.policy.Source => ({ core, everything: false, targets, except });

const group = (key: string): resource.ID => ({ type: "group", key });
const channel = (key: string): resource.ID => ({ type: "channel", key });

interface SetUpParams {
  policy?: Partial<replication.policy.Policy>;
  state?: link.State;
  /** The statuses on the Core that gets the copies. */
  here?: Status[];
  /** The statuses on Pumps. */
  there?: Status[];
}

/** Turbine hall gets copies, and Pumps and Tanks send. Nobody reads Tanks. */
const setUp = ({
  policy = { cores: [source(PUMPS, [group("valves")])] },
  state,
  here = [],
  there = [],
}: SetUpParams = {}): Core[] => [
  {
    cluster: HALL,
    name: "Turbine hall",
    reading: {
      policies: [policyOf(policy)],
      links: [
        linkTo("to-pumps", PUMPS, "Pumps", state),
        linkTo("to-tanks", TANKS, "Tanks"),
      ],
      statuses: new Map(here.map((s) => [s.key, s])),
      names: new Map(),
    },
  },
  {
    cluster: PUMPS,
    name: "Pumps",
    reading: {
      policies: [],
      links: [linkTo("from-pumps", HALL, "Turbine hall")],
      statuses: new Map(there.map((s) => [s.key, s])),
      names: new Map([
        ["group:valves", "Valves"],
        ["group:motors", "Motors"],
        ["channel:1", "speed"],
      ]),
    },
  },
  { cluster: TANKS, name: "Tanks", reading: null, reason: "Not connected" },
];

const parse = (details: unknown): replication.policy.Details | undefined =>
  details as replication.policy.Details | undefined;

const lineOf = (params?: SetUpParams) => {
  const [line] = createLines({ cores: setUp(params), parse });
  return line;
};

const UP_TO_DATE = statusOf("replication:from-pumps", "success", "Nothing waits");

describe("lines", () => {
  describe("what a policy copies", () => {
    it("should name two things, and the first of three with all names for the search", () => {
      const two = [group("valves"), group("motors")];
      expect(lineOf({ policy: { cores: [source(PUMPS, two)] } }).title).toBe(
        "Motors and Valves",
      );
      const three = [...two, channel("1")];
      const line = lineOf({ policy: { cores: [source(PUMPS, three)] } });
      expect(line.title).toBe("Motors and 2 others");
      expect(line.names).toEqual(["Motors", "speed", "Valves"]);
    });

    it("should count what a Core that is away cannot name", () => {
      const cores = [source(TANKS, [group("a"), group("b")])];
      expect(lineOf({ policy: { cores } }).title).toBe("2 folders");
    });

    it("should name what everything leaves out", () => {
      const core = { ...source(PUMPS, [], [group("valves")]), everything: true };
      const line = lineOf({ policy: { every: true, cores: [core] } });
      expect(line).toMatchObject({
        title: "Everything",
        beside: "except Valves",
        from: "Every Core",
      });
    });

    it("should tell a Core that sends a part from the ones that send everything", () => {
      const cores = [source(PUMPS, [group("valves")])];
      expect(lineOf({ policy: { every: true, cores } }).beside).toBe(
        "only Valves of Pumps",
      );
    });

    it("should say that a policy with no target left copies nothing", () => {
      expect(lineOf({ policy: { cores: [source(PUMPS, [])] } })).toMatchObject({
        title: "Nothing",
        beside: "What it named is deleted",
      });
    });
  });

  describe("the state of a policy", () => {
    it("should be up to date only with a status that says so", () => {
      expect(stateText(lineOf())).toBe("Starting");
      expect(stateText(lineOf({ there: [UP_TO_DATE] }))).toBe("Up to date");
    });

    it("should count the Cores that are up to date", () => {
      const line = lineOf({ policy: { every: true }, there: [UP_TO_DATE] });
      expect(stateText(line)).toBe("1 of 2 up to date");
      expect(line.senders.map(({ name }) => name)).toEqual(["Pumps", "Tanks"]);
    });

    it("should say that the link is down before anything else", () => {
      const line = lineOf({ state: "disconnected", there: [UP_TO_DATE] });
      expect(stateText(line)).toBe("Not connected");
      expect(line.senders.some(isBroken)).toBe(true);
    });

    it("should show an answer only on the policy that it is about", () => {
      const refused = (policy: string): Status =>
        statusOf("replication_policies:to-pumps", "error", "Pumps refused 1 policy", {
          link: "to-pumps",
          waiting: 0,
          answers: [{ policy, result: { type: "refused", reason: "" } }],
        });
      expect(stateText(lineOf({ here: [refused(POLICY)] }))).toBe(
        "Pumps refused 1 policy",
      );
      expect(stateText(lineOf({ here: [refused(TANKS)], there: [UP_TO_DATE] }))).toBe(
        "Up to date",
      );
    });

    it("should show a policy that is not delivered yet", () => {
      const waiting = statusOf(
        "replication_policies:to-pumps",
        "warning",
        "Not delivered yet",
        { link: "to-pumps", waiting: 1, answers: [] },
      );
      const line = lineOf({ here: [waiting] });
      expect(stateText(line)).toBe("Not delivered yet");
      expect(line.senders.some(isBroken)).toBe(false);
    });

    it("should show an error of the Core that sends", () => {
      const deleted = "2 channels were deleted on Turbine hall";
      const line = lineOf({
        there: [statusOf("replication:from-pumps", "error", deleted)],
      });
      expect(stateText(line)).toBe(deleted);
      expect(line.senders.some(isBroken)).toBe(true);
    });

    it("should name a sender that the receiving Core has no link to", () => {
      const gone = "55555555-5555-4555-8555-555555555555";
      const line = lineOf({ policy: { cores: [source(gone, [group("a")])] } });
      expect(line.senders[0]).toMatchObject({
        level: "error",
        message: "Not linked to Turbine hall",
      });
    });
  });

  it("should list a Core once when two links lead to it", () => {
    const [hall, ...rest] = setUp();
    const cores = [
      { ...hall, reading: null, reason: "Connecting" },
      hall,
      ...rest,
      hall,
    ];
    expect(createLines({ cores, parse })).toHaveLength(1);
  });

  it("should say whose policies are not shown, and stay quiet before an answer", () => {
    const [hall, pumps, tanks] = setUp();
    expect(
      missingTexts([hall, { ...pumps, reading: null, reason: undefined }, tanks]),
    ).toEqual(["Policies kept on Tanks are not shown. Not connected."]);
  });

  it("should collect what to read the names of, for each Core once", () => {
    const cores = setUp({
      policy: {
        cores: [
          source(PUMPS, [group("valves"), group("motors")], [channel("1")]),
          source(TANKS, [group("a")]),
        ],
      },
    });
    const names = namedIn([...cores, ...cores]);
    expect(names.get(PUMPS)).toEqual([channel("1"), group("motors"), group("valves")]);
    expect(names.get(TANKS)).toEqual([group("a")]);
  });
});
