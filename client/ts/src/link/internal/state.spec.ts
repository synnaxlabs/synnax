// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { binary } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { installation } from "@/installation";
import { link } from "@/link/internal";
import { createTestClient } from "@/testutil";

const PATH = "/installation/retrieve";

// What the first release with links answers to a Core of another minor release.
const { calls } = z
  .object({
    calls: z.object({ path: z.string(), answers: z.unknown().array() }).array(),
  })
  .parse(
    JSON.parse(
      readFileSync(
        new URL(
          "../../../../../core/testdata/link_update/vectors.json",
          import.meta.url,
        ),
        "utf8",
      ),
    ),
  );
const ANSWERS = calls.find(({ path }) => path.endsWith(PATH))?.answers ?? [];

/** Reads the state from a Core that answers with the JSON text. */
const read = async (answer: string): Promise<link.UpdateState | null> =>
  await link.retrieveUpdate(
    new installation.Client({
      unary: {
        use: () => {},
        send: async (target, _, __, resSchema) => {
          expect(target).toEqual(PATH);
          return await Promise.resolve(
            binary.JSON_CODEC.decodeString(answer, resSchema),
          );
        },
      },
      file: {
        use: () => {},
        upload: async () => await Promise.reject(new Error("no file")),
        download: async () => await Promise.reject(new Error("no file")),
      },
    }),
  );

describe("retrieveUpdate", () => {
  it("should have recorded answers", () => {
    expect(ANSWERS.length).toBeGreaterThan(1);
  });

  it.each(ANSWERS.map((answer) => [JSON.stringify(answer)]))(
    "should read each recorded answer (%#)",
    async (answer) => {
      const isService = !answer.includes('"installation":null');
      const state = await read(answer);
      if (!isService) expect(state).toBeNull();
      else expect(state?.state.version).toEqual("0.64.0");
    },
  );

  it("should read values that this release does not know", async () => {
    const state = await read(
      JSON.stringify({
        installation: {
          state: {
            version: "0.99.0",
            phase: "resting",
            activities: [{ type: "flight", name: "Apollo", started: "1", crew: 3 }],
          },
          update: {
            from: "0.98.0",
            to: "0.99.0",
            phase: "checking",
            step: "polish",
            undo: false,
            started: "1",
          },
          update_blocks: ["on_holiday"],
        },
      }),
    );
    expect(state).toMatchObject({
      state: { phase: "resting", activities: [{ type: "flight", name: "Apollo" }] },
      update: { phase: "checking", step: "polish" },
      updateBlocks: ["on_holiday"],
    });
  });

  it("should return null for a real Core that does not run as a service", async () => {
    const client = createTestClient();
    await expect(link.retrieveUpdate(client.installation)).resolves.toBeNull();
  });
});
