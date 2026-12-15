// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { imex, project, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { pickFiles } from "@/platform/import/testutil";

const client = createTestClient();

// The largest unary request body that the Core reads (freighter/go/http/router.go).
const REQUEST_LIMIT = 4 << 20;

const createProject = async (): Promise<project.Project> =>
  await client.projects.create({ name: uniqueName("project") });

/**
 * Returns the text of a schematic file of about size bytes, as an export of a schematic
 * with many text boxes writes it, under the name name.
 */
const largeSchematicFile = async (
  proj: project.Project,
  name: string,
  size: number,
): Promise<string> => {
  const one = await client.schematics.create({
    project: proj.key,
    name: uniqueName("template"),
    nodes: [
      {
        key: "node-0",
        position: { x: 0, y: 0 },
        config: { variant: "text_box", value: "PT-101 discharge pressure" },
      },
    ],
  });
  const stream = await client.imex.export(schematic.resourceID(one.key), {
    encoding: "JSON",
  });
  const exported = JSON.parse(await new Response(stream).text()) as {
    name: string;
    nodes: { key: string; position: { x: number; y: number } }[];
  };
  const [node] = exported.nodes;
  const withNodes = (count: number): string =>
    JSON.stringify(
      {
        ...exported,
        name,
        nodes: Array.from({ length: count }, (_, i) => ({
          ...node,
          key: `node-${i}`,
          position: { x: (i % 100) * 150, y: Math.floor(i / 100) * 60 },
        })),
      },
      null,
      2,
    );
  const base = withNodes(1).length;
  const perNode = withNodes(2).length - base;
  return withNodes(1 + Math.floor((size - base) / perNode));
};

describe("import through the change dialog, round 2", () => {
  it(
    "should import a schematic file that the import route takes",
    {
      timeout: 60_000,
    },
    async () => {
      const control = await createProject();
      const proj = await createProject();
      const name = uniqueName("large");
      const text = await largeSchematicFile(control, name, 3_900_000);
      const bytes = new TextEncoder().encode(text);
      // The file is under the Core's request limit, so the import route that the Console
      // used before takes it as it is.
      expect(bytes.byteLength).toBeLessThan(REQUEST_LIMIT);
      await client.imex.import(bytes, {
        ...imex.JSON_OPTIONS,
        filename: "Large.json",
        parent: project.resourceID(control.key),
      });
      expect(
        (await client.schematics.retrieve({ projects: [control.key] })).filter(
          (s) => s.name === name,
        ),
      ).toHaveLength(1);
      // The file names no channel, so the Console imports it with no question.
      await pickFiles(client, proj, [{ name: "Large.json", text }]);
      await waitFor(
        async () => {
          const dialog = screen.queryByRole("dialog");
          expect(dialog?.textContent ?? "").not.toContain("Failed");
          expect(
            (await client.schematics.retrieve({ projects: [proj.key] })).map(
              (s) => s.name,
            ),
          ).toEqual([name]);
        },
        { timeout: 30_000 },
      );
    },
  );
});
