// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { errors } from "@/errors";
import { zod } from "@/zod";
import { parseExpectingError } from "@/zod/testutil";

const SECRET = "made-up-value";
const secretZ = zod.sensitive(z.string());

// Every form that an error leaves the process in.
const textOf = (err: zod.ParseError): string =>
  [
    err.message,
    String(err),
    JSON.stringify(err.input),
    JSON.stringify(err.issues),
    JSON.stringify(err.toStatus()),
    JSON.stringify(errors.encode(err)),
    String(err.cause),
  ].join("\n");

describe("zod.sensitive", () => {
  it("should not change what the schema accepts", () => {
    expect(zod.parse(z.object({ password: secretZ }), { password: SECRET })).toEqual({
      password: SECRET,
    });
  });

  it("should name the bad field and redact the sensitive one beside it", () => {
    const err = parseExpectingError(z.object({ port: z.number(), password: secretZ }), {
      port: "bad",
      password: SECRET,
    });
    expect(err.message).toContain('"port": "bad"');
    expect(err.message).toContain('"password": "[redacted]"');
    expect(err.input).toEqual({ port: "bad", password: "[redacted]" });
    expect(textOf(err)).not.toContain(SECRET);
  });

  it.each<[string, z.ZodType, unknown]>([
    ["the bad value itself", zod.sensitive(z.string().max(2)), SECRET],
    ["an optional", z.object({ s: secretZ.optional(), n: z.number() }), { s: SECRET }],
    [
      "a nullToUndefined",
      z.object({ s: zod.nullToUndefined(secretZ), n: z.number() }),
      { s: SECRET },
    ],
    ["a schema with a later check", z.object({ s: secretZ.max(2) }), { s: SECRET }],
    ["an array", z.object({ s: secretZ.array(), n: z.number() }), { s: [SECRET] }],
    ["a tuple", z.tuple([z.number(), secretZ]), ["bad", SECRET]],
    ["a tuple rest", z.tuple([z.number()], secretZ), ["bad", SECRET]],
    [
      "a record",
      z.object({ s: z.record(z.string(), secretZ), n: z.number() }),
      { s: { a: SECRET } },
    ],
    ["a catchall", z.object({ n: z.number() }).catchall(secretZ), { s: SECRET }],
    [
      "an intersection",
      z.intersection(z.object({ n: z.number() }), z.object({ s: secretZ })),
      { s: SECRET },
    ],
    [
      "a lazy schema",
      z.object({ s: z.lazy(() => z.object({ v: secretZ })), n: z.number() }),
      { s: { v: SECRET } },
    ],
    [
      "a discriminated union",
      z.discriminatedUnion("type", [
        z.object({ type: z.literal("a"), n: z.number() }),
        z.object({ type: z.literal("b"), n: z.number(), s: secretZ }),
      ]),
      { type: "b", s: SECRET },
    ],
    [
      "a refined object",
      z.object({ s: secretZ }).refine(() => false, { path: ["n"] }),
      { s: SECRET },
    ],
    [
      "a marked object",
      z.object({ s: zod.sensitive(z.object({ v: z.string() })), n: z.number() }),
      { s: { v: SECRET } },
    ],
  ])("should redact through %s", (_, schema, input) => {
    const err = parseExpectingError(schema, input);
    expect(textOf(err)).not.toContain(SECRET);
    expect(err.message).toContain("[redacted]");
  });

  it.each<[string, unknown]>([
    ["a field with a wrong name", { passwrd: SECRET }],
    ["an array in place of the object", [SECRET]],
  ])("should redact %s beside a sensitive field", (_, input) => {
    const err = parseExpectingError(z.object({ password: secretZ }), input);
    expect(textOf(err)).not.toContain(SECRET);
  });

  it("should show a field that another option of the union knows", () => {
    const schema = z.discriminatedUnion("source", [
      z.object({ source: z.literal("stored"), value: secretZ }),
      z.object({ source: z.literal("file"), path: z.string(), n: z.number() }),
    ]);
    const err = parseExpectingError(schema, { source: "file", path: "key.pem" });
    expect(err.message).toContain('"path": "key.pem"');
  });

  it("should show a missing sensitive field as missing", () => {
    const err = parseExpectingError(z.object({ password: secretZ }), {});
    expect(err.message).toContain('"password": <missing>');
  });

  it("should leave the caller's input unchanged", () => {
    const input = { n: "bad", nested: { password: SECRET } };
    parseExpectingError(
      z.object({ n: z.number(), nested: z.object({ password: secretZ }) }),
      input,
    );
    expect(input.nested.password).toBe(SECRET);
  });
});
