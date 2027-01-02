// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, status } from "@synnaxlabs/client";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { CoreLink } from "@/platform/core-link";

describe("CoreLink.showBackupsLabel", () => {
  it.each([
    [1, "Show"],
    [7, "Show all 7"],
  ])("should label the list of %i backups", (count, label) => {
    expect(CoreLink.showBackupsLabel(count)).toBe(label);
  });
});

interface Params {
  key?: link.Key;
  name?: string;
  cluster?: string;
  keep?: number;
}

const create = ({
  key = uuid.create(),
  name = "Hall",
  cluster,
  keep,
}: Params): link.Link =>
  link.linkZ.parse({
    key,
    name,
    route: { type: "dial", address: { host: "hall.example.com" } },
    secret: uuid.create(),
    backups: keep == null ? undefined : { interval: TimeSpan.days(1), keep },
    status: status.create<typeof link.statusDetailsZ>({
      key,
      name,
      variant: "info",
      message: "Connected",
      time: TimeStamp.now(),
      details: link.statusDetailsZ.parse({ link: key, state: "connected", cluster }),
    }),
  });

const HALL = uuid.create();

describe("CoreLink.findSharers", () => {
  it("should find the other links that keep, or can keep, the same backups", () => {
    const of = create({ cluster: HALL, keep: 7 });
    const same = create({ cluster: HALL, keep: 3 });
    const lost = create({ keep: 3 });
    const keepsNone = create({ cluster: HALL });
    const elsewhere = create({ cluster: uuid.create(), keep: 3 });
    const links = [of, same, lost, keepsNone, elsewhere];
    expect(CoreLink.findSharers(links, of)).toEqual([same, lost]);
  });
});

describe("CoreLink.describeRest", () => {
  const low = "00000000-0000-4000-8000-000000000001";
  const middle = "00000000-0000-4000-8000-000000000002";
  const high = "00000000-0000-4000-8000-000000000003";
  const spare = { key: middle, name: "Spare", cluster: HALL };
  const STAYS = "Office still keeps backups of Hall over the link Spare.";
  const ENDS = "Office makes no more backups of Hall.";
  const deletes = (which: string): string => `${STAYS} It deletes the ${which}.`;

  it.each([
    { title: "no other link", sharers: [], text: ENDS },
    {
      title: "only a link that never said where it leads",
      sharers: [create({ keep: 3 })],
      text: ENDS,
    },
    {
      title: "a link that keeps as many",
      sharers: [create({ ...spare, keep: 9 })],
      text: STAYS,
    },
    {
      title: "a link that keeps one fewer",
      sharers: [create({ ...spare, keep: 8 })],
      text: deletes("oldest one"),
    },
    {
      title: "several links, of which the largest number holds",
      sharers: [create({ cluster: HALL, keep: 2 }), create({ ...spare, keep: 5 })],
      text: deletes("4 oldest ones"),
    },
    {
      title: "an unknown link with a lower key, which stops each delete",
      sharers: [create({ ...spare, keep: 5 }), create({ key: low, keep: 1 })],
      text: STAYS,
    },
    {
      title: "an unknown link with a higher key, which stops none",
      sharers: [create({ ...spare, keep: 5 }), create({ key: high, keep: 1 })],
      text: deletes("4 oldest ones"),
    },
  ])("should say what 9 backups become with $title", ({ sharers, text }) => {
    const params = { hereName: "Office", name: "Hall", stored: 9, sharers };
    expect(CoreLink.describeRest(params)).toBe(text);
  });
});
