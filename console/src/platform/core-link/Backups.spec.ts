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

describe("CoreLink.findSharers", () => {
  const create = (cluster?: string, keep?: number): link.Link => {
    const key = uuid.create();
    return link.linkZ.parse({
      key,
      name: "Hall",
      route: { type: "dial", address: { host: "hall.example.com" } },
      secret: uuid.create(),
      backups: keep == null ? undefined : { interval: TimeSpan.days(1), keep },
      status: status.create<typeof link.statusDetailsZ>({
        key,
        name: "Hall",
        variant: "info",
        message: "Connected",
        time: TimeStamp.now(),
        details: link.statusDetailsZ.parse({ link: key, state: "connected", cluster }),
      }),
    });
  };
  const hall = uuid.create();
  const of = create(hall, 7);
  const same = create(hall, 3);
  const lost = create(undefined, 3);
  const links = [of, same, lost, create(hall), create(uuid.create(), 3)];

  it("should find the other links that keep backups of the same Core", () => {
    expect(CoreLink.findSharers(links, of)).toEqual([same]);
  });

  it("should count a link that never said where it leads when it may", () => {
    expect(CoreLink.findSharers(links, of, true)).toEqual([same, lost]);
  });
});
