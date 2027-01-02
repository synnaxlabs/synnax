// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, status } from "@synnaxlabs/client";
import { Size, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  type Cluster,
  createCluster,
  type Delays,
  type Reading,
} from "@/feature/cluster/members";

const ENGINE = uuid.create();

const createLink = (
  name: string,
  cluster: string,
  state: link.State = "connected",
): link.Link => {
  const key = uuid.create();
  return link.linkZ.parse({
    key,
    name,
    route: { type: "dial", address: { host: "central.example.com" } },
    secret: uuid.create(),
    status: {
      key,
      name,
      variant: "info",
      message: state,
      time: TimeStamp.now(),
      details: { link: key, state, cluster },
    },
  });
};

const reports = (...links: link.Link[]): Reading => ({
  report: { links, failed: [], delays: {}, backups: {} },
  error: null,
});

const delayed = (l: link.Link, milliseconds: number): Delays => ({
  [l.key]: TimeSpan.milliseconds(milliseconds),
});

const create = (
  links: link.Link[],
  readings: Record<link.Key, Reading> = {},
  isConnected = true,
  delays: Delays = {},
): Cluster =>
  createCluster({
    here: { name: "Engine", cluster: ENGINE },
    reading: { report: { links: [], failed: [], delays, backups: {} }, error: null },
    isConnected,
    links,
    readings,
  });

/** The link of the picture between two Cores that are not this one. */
const between = ({ pairs }: Cluster, a: link.Link, b: link.Link) =>
  pairs.filter(({ ends }) => ends.includes(a.key) && ends.includes(b.key));

describe("createCluster", () => {
  const [pumps, central] = [uuid.create(), uuid.create()];

  it("should draw a link that two other Cores report once, in its worse state", () => {
    const a = createLink("Pumps", pumps);
    const b = createLink("Central", central);
    const cluster = create([a, b], {
      [a.key]: reports(createLink("Central", central)),
      [b.key]: reports(createLink("Pumps", pumps, "disconnected")),
    });
    expect(between(cluster, a, b).map(({ state }) => state)).toEqual(["disconnected"]);
    expect(cluster.pairs).toHaveLength(3);
  });

  it("should leave out a link to a Core that this one has no link to", () => {
    const a = createLink("Pumps", pumps);
    const { members, pairs } = create([a], {
      [a.key]: reports(createLink("Stranger", uuid.create())),
    });
    expect(members.map(({ name }) => name)).toEqual(["Engine", "Pumps"]);
    expect(pairs.map(({ ends }) => ends)).toEqual([[members[0].key, a.key]]);
  });

  it("should keep the links of a Core that went away, in an unknown state", () => {
    const a = createLink("Pumps", pumps, "disconnected");
    const b = createLink("Central", central);
    const cluster = create([a, b], { [a.key]: reports(createLink("C", central)) });
    expect(between(cluster, a, b).map(({ state }) => state)).toEqual(["unknown"]);
  });

  it("should say that a Core is silent when its link is up and it does not answer", () => {
    const a = createLink("Pumps", pumps);
    const { members } = create([a], {
      [a.key]: { report: null, error: new Error("too late") },
    });
    expect(members[1]).toMatchObject({ state: "silent", description: "too late" });
  });

  it("should show a Core with two links once, by the link that works", () => {
    const down = createLink("Old", pumps, "disconnected");
    const up = createLink("New", pumps);
    const { members } = create([down, up]);
    expect(members.map(({ name }) => name)).toEqual(["Engine", "New"]);
  });

  it("should not mark two other Cores while one link between them works", () => {
    const a = createLink("Pumps", pumps);
    const b = createLink("Central", central);
    const old = createLink("Old", central, "disconnected");
    const cluster = create([a, b], {
      [a.key]: reports(old, createLink("New", central)),
      [b.key]: reports(createLink("Pumps", pumps)),
    });
    expect(between(cluster, a, b).map(({ state }) => state)).toEqual(["connected"]);
  });

  it("should take the delay of a link between two other Cores from either one", () => {
    const a = createLink("Pumps", pumps);
    const b = createLink("Central", central);
    const [toCentral, toPumps] = [createLink("B", central), createLink("A", pumps)];
    const quiet = reports(toCentral);
    const telling: Reading = {
      report: {
        links: [toPumps],
        failed: [],
        delays: delayed(toPumps, 12),
        backups: {},
      },
      error: null,
    };
    const cluster = create([a, b], { [a.key]: quiet, [b.key]: telling });
    expect(between(cluster, a, b)[0].delay?.milliseconds).toEqual(12);
  });

  it("should show no old delay on a link that is down", () => {
    const a = createLink("Pumps", pumps, "disconnected");
    const { pairs } = create([a], {}, true, delayed(a, 12));
    expect(pairs[0].delay).toBeUndefined();
  });

  it("should show nothing old of this Core while it does not answer", () => {
    const a = createLink("Pumps", pumps);
    const load = { cpu: 1, memory: 2, recording: Size.bytes(3) };
    const report = { links: [], failed: [], load, delays: delayed(a, 40), backups: {} };
    const draw = (error: Error | null): Cluster =>
      createCluster({
        here: { name: "Engine" },
        reading: { report, error },
        isConnected: true,
        links: [a],
        readings: {},
      });
    expect(draw(null).members[0].load).toBe(load);
    expect(draw(null).pairs[0].delay?.milliseconds).toBe(40);
    const { members, pairs } = draw(new Error("No answer"));
    expect(members[0].load).toBeUndefined();
    expect(pairs[0].delay).toBeUndefined();
  });

  it("should show no old load of a Core that does not answer", () => {
    const a = createLink("Pumps", pumps);
    const load = { cpu: 1, memory: 2, recording: Size.bytes(3) };
    const { members } = create([a], {
      [a.key]: {
        report: { links: [], failed: [], delays: {}, backups: {}, load },
        error: new Error("No answer"),
      },
    });
    expect(members[1].load).toBeUndefined();
  });

  it("should say of two Cores that back up each other who keeps what", () => {
    const backups: link.Backups = { interval: TimeSpan.days(1), keep: 7 };
    const a = { ...createLink("Pumps", pumps), backups };
    const { members } = create([a], {
      [a.key]: reports({ ...createLink("Engine", ENGINE), backups }),
    });
    expect(members.map(({ kept }) => kept.map(({ on }) => on.name))).toEqual([
      ["Pumps"],
      ["Engine"],
    ]);
  });

  it("should keep how the backups go while this Core does not answer", () => {
    const backups: link.Backups = { interval: TimeSpan.days(1), keep: 7 };
    const a = { ...createLink("Pumps", pumps), backups };
    const last = status.create<typeof link.backup.statusDetailsZ>({
      variant: "success",
      message: "Made a backup",
      details: link.backup.statusDetailsZ.parse({ link: a.key }),
    });
    const report = { links: [a], failed: [], delays: {}, backups: { [a.key]: last } };
    const { members } = createCluster({
      here: { name: "Engine", cluster: ENGINE },
      reading: { report, error: new Error("No answer") },
      isConnected: true,
      links: [a],
      readings: {},
    });
    expect(members[1].kept.map((kept) => kept.status)).toEqual([last]);
  });

  it("should show backups on a Core that this one has not reached yet", () => {
    const backups: link.Backups = { interval: TimeSpan.days(1), keep: 7 };
    const a = { ...createLink("Pumps", pumps), backups, status: undefined };
    const { members } = create([a]);
    expect(members[1].kept.map(({ on }) => on.name)).toEqual(["Engine"]);
  });

  it("should know no state while this Core is out of reach", () => {
    const { members, pairs } = create([createLink("Pumps", pumps)], {}, false);
    const states = [...members, ...pairs].map(({ state }) => state);
    expect(new Set(states)).toEqual(new Set(["unknown"]));
  });
});
