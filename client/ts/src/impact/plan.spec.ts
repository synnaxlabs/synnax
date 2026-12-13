// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors, url } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it } from "vitest";

// The channel module loads first, before errors and impact. Decoding the error below
// must not need impact's schema, which reads the channel module as it loads.
import { channel } from "@/channel";
import { impact } from "@/impact";
import { PlanChangedError } from "@/index";
import { Transport } from "@/transport";

// A transport registers the decoders of every error the Core sends.
beforeAll(
  () =>
    new Transport({ url: new url.URL({ host: "localhost", port: 1 }), insecure: true }),
);

describe("planOf", () => {
  it("should parse the plan that a decoded plan-changed error carries", () => {
    const keys = [channel.keyZ.parse(1048577)];
    const sent = {
      entries: [
        {
          record: { type: "lineplot", key: "8c1b8c4e-6c1e-4a5e-9a39-4f1a3e0c2b11" },
          effect: "detach",
          choices: [],
        },
      ],
      kept: 0,
      token: "0123456789abcdef",
      records: keys.map((key) => channel.resourceID(key)),
    };
    const decoded = errors.decode({
      type: "sy.impact.plan_changed",
      data: JSON.stringify(sent),
    });
    expect(decoded).toSatisfy(PlanChangedError.matches);
    const changed = decoded as PlanChangedError;
    expect(changed.message).toEqual("the records that the change touches changed");
    expect(impact.planOf(changed)).toEqual(impact.planZ.parse(sent));
  });
});

describe("entryZ", () => {
  const record = { type: "arc", key: "8c1b8c4e-6c1e-4a5e-9a39-4f1a3e0c2b11" };

  it("should parse the notes of an entry", () => {
    const notes: impact.Note[] = ["bare_rebind", "unreadable_path"];
    expect(
      impact.entryZ.parse({ record, effect: "keep", choices: [], notes }).notes,
    ).toEqual(notes);
  });

  it("should parse an entry with no notes as one with none", () => {
    expect(impact.entryZ.parse({ record, effect: "keep", choices: [] }).notes).toEqual(
      [],
    );
  });
});
