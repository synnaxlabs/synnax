// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Middleware } from "@synnaxlabs/freighter";
import { TimeSpan, uuid } from "@synnaxlabs/x";
import { mustAt, uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { query } from "@/query";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const named = (key: string) => ({ type: "named", key });

describe("mapNamed", () => {
  it("should replace each named reference, at any depth", () => {
    const value = { title: { style: named("a") }, axes: [{ style: named("b") }] };
    expect(query.mapNamed(value, ({ key }) => ({ type: "fixed", key }))).toEqual({
      title: { style: { type: "fixed", key: "a" } },
      axes: [{ style: { type: "fixed", key: "b" } }],
    });
    expect(value.title.style).toEqual(named("a"));
  });

  it("should take out a reference that the map returns undefined for", () => {
    const value = { color: named("a"), style: named("b") };
    const mapped = query.mapNamed(value, (ref) => (ref.key === "a" ? undefined : ref));
    expect(mapped.color).toBeUndefined();
    expect(mapped.style).toBe(value.style);
  });

  it("should return the value itself when the map leaves every reference", () => {
    const value = [{ style: named("a"), at: TimeSpan.seconds(1), n: null }];
    expect(query.mapNamed(value, (ref) => ref)).toBe(value);
  });

  it("should leave an object that only looks like a reference", () => {
    const value = [{ type: "fixed", key: "a" }, { type: "named" }, "named"];
    expect(query.mapNamed(value, () => null)).toBe(value);
  });
});

describe("references", () => {
  const admin = createTestClient();
  const FIXED = { type: "fixed", value: "carried" };

  // Two colors and two text styles of a project, and one reference that no Core knows.
  const setup = async () => {
    const { key: project } = await admin.projects.create({
      name: uniqueName("project"),
    });
    const colors = await admin.colors.create([
      { name: uniqueName("color"), light: "#ff0000", project },
      { name: uniqueName("color"), light: "#00ff00", project },
    ]);
    const styles = await admin.textStyles.create([
      { name: uniqueName("style"), size: 31, weight: 650, project },
      { name: uniqueName("style"), size: 32, weight: 650, project },
    ]);
    const known = [...colors, ...styles].map(({ key }) => named(key));
    const elsewhere = uuid.create();
    const inlines = Object.fromEntries(
      [...known.map(({ key }) => key), elsewhere].map((key) => [key, FIXED]),
    );
    return { project, known, value: [...known, named(elsewhere)], inlines };
  };

  it("should ask the Core once for each kind of record that it does not hold", async () => {
    const { project, known, value, inlines } = await setup();
    const middleware = vi.fn<Middleware>(async (ctx, next) => await next(ctx));
    // With a change stream, a go-live, a drop, or a miss reads the records again.
    const client = createTestClient({ cache: false, middleware: [middleware] });
    const once = ["color/retrieve", "text/style/retrieve"];
    const requests = () =>
      middleware.mock.calls
        .map(([ctx]) => mustAt(ctx.target.split("/api/v1/"), -1))
        .filter((target) => once.includes(target))
        .sort();
    const fitted = await client.references.fit(value, project, inlines);
    expect(fitted).toEqual([...known, FIXED]);
    expect(requests()).toEqual(once);
    expect(await client.references.fit(known, project, inlines)).toBe(known);
    expect(requests()).toEqual(once);
  });

  it("should inline what the copy carries when the user cannot read the records", async () => {
    const { project, value, inlines } = await setup();
    const client = await createTestClientWithPolicy(admin, []);
    const fitted = await client.references.fit(value, project, inlines);
    expect(fitted).toEqual(value.map(() => FIXED));
  });
});
