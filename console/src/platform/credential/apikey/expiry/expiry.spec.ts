// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Expiry } from "@/platform/credential/apikey/expiry";

const NOW = TimeStamp.seconds(1_000_000);
const NANOS_PER_DAY = Number(TimeSpan.DAY.valueOf());

describe("apikey/expiry", () => {
  it("should accept the lifetime limit as a number of nanoseconds", () => {
    expect(Expiry.choices(60 * NANOS_PER_DAY)).toEqual(["30d", "custom", "longest"]);
    expect(Expiry.preselect(60 * NANOS_PER_DAY)).toBe("30d");
    expect(Expiry.preselectCustom(NOW.nanoseconds, NANOS_PER_DAY)).toEqual(
      NOW.add(TimeSpan.DAY).sub(TimeSpan.HOUR),
    );
  });

  it("should accept each instant as a Date", () => {
    const expires = NOW.add(TimeSpan.days(12));
    expect(Expiry.resolve("custom", expires.date())).toEqual({
      type: "at",
      value: expires,
    });
    expect(Expiry.relative(expires.date(), NOW.date())).toBe("in 12 days");
    expect(Expiry.nextChange(expires.date(), NOW.date())).toEqual(
      expires.sub(TimeSpan.days(11)),
    );
  });
});
