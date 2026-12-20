// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import {
  bind,
  countAdapters,
  parse,
  read,
  refresh,
} from "@/server/license/fingerprint";
import { HASH_A, HASH_B, HASH_C, HASH_D } from "@/server/license/testutil";

describe("fingerprint.parse", () => {
  it("should split on commas, spaces, and new lines and drop duplicates", () => {
    expect(parse(`${HASH_A}, ${HASH_B}\n${HASH_A}  `)).toEqual([HASH_A, HASH_B]);
  });

  it("should lowercase uppercase hex", () => {
    expect(parse(HASH_A.toUpperCase())).toEqual([HASH_A]);
  });

  it("should read scheme 2 hashes after their prefix", () => {
    expect(parse(`${HASH_A},2:${HASH_B.toUpperCase()}`)).toEqual([
      HASH_A,
      `2:${HASH_B}`,
    ]);
  });

  it("should reject an unknown scheme prefix", () => {
    expect(() => parse(`3:${HASH_A}`)).toThrow(
      `"3:${HASH_A}" is not part of a fingerprint`,
    );
  });

  it("should reject an empty paste", () => {
    expect(() => parse(" \n ")).toThrow("Enter the machine's fingerprint");
  });

  it("should name the value that is not a hash", () => {
    expect(() => parse(`${HASH_A}, nope`)).toThrow(
      '"nope" is not part of a fingerprint',
    );
  });
});

describe("fingerprint.read", () => {
  it("should read a fingerprint pasted on its own", () => {
    expect(read(` ${HASH_A}\n${HASH_B} `)).toEqual([HASH_A, HASH_B]);
  });

  it("should read one hash per line when a scheme 2 hash follows a scheme 1 hash", () => {
    const text = `${HASH_A}\n2:${HASH_B}`;
    expect(read(text)).toEqual([HASH_A, `2:${HASH_B}`]);
    expect(read(text.replace("\n", "\r\n"))).toEqual([HASH_A, `2:${HASH_B}`]);
  });

  it("should read the fingerprint inside an activation link", () => {
    const link = `https://portal.synnaxlabs.com/licenses/activate?fingerprint=${HASH_A}%2C${HASH_B}&name=rig`;
    expect(read(link)).toEqual([HASH_A, HASH_B]);
  });

  it("should reject a link that carries no fingerprint", () => {
    expect(() => read("https://portal.synnaxlabs.com/licenses/activate")).toThrow(
      "Enter the machine's fingerprint",
    );
  });
});

describe("fingerprint.bind", () => {
  it("should bind scheme 1 hashes when no scheme 2 hash is present", () => {
    expect(bind([HASH_A, HASH_B])).toEqual({ scheme: 1, hashes: [HASH_A, HASH_B] });
  });

  it("should bind only the scheme 2 hashes when both are present", () => {
    expect(bind([HASH_A, `2:${HASH_B}`])).toEqual({ scheme: 2, hashes: [HASH_B] });
  });

  it("should bind the scheme it is given", () => {
    expect(bind([HASH_A, `2:${HASH_B}`], 1)).toEqual({ scheme: 1, hashes: [HASH_A] });
  });

  it("should refuse a scheme the bound fingerprint has no hash of", () => {
    expect(() => bind([HASH_A], 2)).toThrow("The fingerprint holds no scheme 2 hash");
  });

  it("should bind a floating key to no hashes", () => {
    expect(bind([])).toEqual({ scheme: 1, hashes: [] });
  });
});

describe("fingerprint.countAdapters", () => {
  it("should count one adapter for its hash under each scheme", () => {
    expect(countAdapters([HASH_A, HASH_B, `2:${HASH_C}`, `2:${HASH_A}`])).toBe(2);
  });

  it("should count the hashes of a single scheme", () => {
    expect(countAdapters([`2:${HASH_A}`])).toBe(1);
  });
});

describe("fingerprint.refresh", () => {
  const held = [HASH_A, HASH_B, `2:${HASH_C}`, `2:${HASH_D}`];

  it("should store a request with both schemes as it is", () => {
    expect(refresh(held, [HASH_A, `2:${HASH_C}`])).toEqual([HASH_A, `2:${HASH_C}`]);
  });

  it("should keep the scheme 1 hash of each adapter a scheme 2 request matches", () => {
    expect(refresh(held, [`2:${HASH_D}`])).toEqual([`2:${HASH_D}`, HASH_B]);
  });

  it("should keep the scheme 2 hash of each adapter a scheme 1 request matches", () => {
    expect(refresh(held, [HASH_A])).toEqual([HASH_A, `2:${HASH_C}`]);
  });

  it("should keep nothing when the held seat has one scheme", () => {
    expect(refresh([HASH_A, HASH_B], [HASH_B, HASH_C])).toEqual([HASH_B, HASH_C]);
  });
});
