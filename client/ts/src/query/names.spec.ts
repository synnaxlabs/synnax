// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it } from "vitest";

import type { role } from "@/access/role";
import { ValidationError } from "@/index";
import type { project } from "@/project";
import type { query } from "@/query";
import { CERTIFICATE, createTestClient } from "@/testutil";

const client = createTestClient();

type Create = (name: string, opts?: query.NameOptions) => Promise<{ name: string }>;

let proj: project.Key;
let holder: role.Key;
beforeAll(async () => {
  proj = (await client.projects.create({ name: `Stand 3 ${id.create()}` })).key;
  holder = (await client.access.roles.create({ name: `Holder ${id.create()}` })).key;
});

const CREATES: Record<string, Create> = {
  certificate: async (name, opts) =>
    await client.certificates.create(
      { name, source: "stored", pem: CERTIFICATE.pem },
      opts,
    ),
  color: async (name, opts) =>
    await client.colors.create({ name, light: "#0000FF" }, opts),
  enumeration: async (name, opts) =>
    await client.enumerations.create({ name, project: proj }, opts),
  icd: async (name, opts) =>
    await client.icds.create({ name, project: proj, messages: [] }, opts),
  label: async (name, opts) =>
    await client.labels.create(
      { name, color: { type: "fixed", value: "#0000FF" } },
      opts,
    ),
  lineplot: async (name, opts) =>
    await client.lineplots.create({ name, project: proj }, opts),
  log: async (name, opts) => await client.logs.create({ name, project: proj }, opts),
  panel: async (name, opts) =>
    await client.panels.create({ name, project: proj }, opts),
  policy: async (name, opts) =>
    await client.access.policies.create(
      { name, role: holder, objects: [], actions: ["retrieve"] },
      opts,
    ),
  project: async (name, opts) => await client.projects.create({ name }, opts),
  role: async (name, opts) => await client.access.roles.create({ name }, opts),
  schematic: async (name, opts) =>
    await client.schematics.create({ name, project: proj }, opts),
  secret: async (name, opts) =>
    await client.secrets.create({ name, source: "stored", value: "abc" }, opts),
  symbol: async (name, opts) =>
    await client.schematics.symbols.create(
      { name, data: { drawing: { type: "svg", markup: "<svg></svg>" } } },
      opts,
    ),
  table: async (name, opts) =>
    await client.tables.create({ name, project: proj }, opts),
  task: async (name, opts) =>
    await client.tasks.create(
      { name, type: "labjack_read", config: {} },
      undefined,
      opts,
    ),
  video: async (name, opts) =>
    await client.videos.create({ name, project: proj }, opts),
};

describe.each(Object.entries(CREATES))("the name of a new %s", (_, create) => {
  it("should refuse a name that is taken", async () => {
    const name = `Fridge ${id.create()}`;
    await create(name);
    await expect(create(name)).rejects.toSatisfy(ValidationError.matches);
  });

  it("should number a name that is taken with renameIfTaken", async () => {
    const name = `Fridge ${id.create()}`;
    await create(name, { renameIfTaken: true });
    const second = await create(name, { renameIfTaken: true });
    expect(second.name).toBe(`${name} (1)`);
  });
});
