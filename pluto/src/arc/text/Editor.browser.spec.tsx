// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type arc } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Arc } from "@/arc";
import { Code } from "@/code";
import { Errors } from "@/errors";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const MONACO_TIMEOUT = 60_000;

const modelURI = (): string | null => {
  const uri = document
    .querySelector(".pluto-editor [data-uri]")
    ?.getAttribute("data-uri");
  return uri == null ? null : decodeURIComponent(uri);
};

describe("Arc.Text.Editor", { timeout: MONACO_TIMEOUT }, () => {
  it.each<arc.Type>(["automation", "module"])(
    "should open the text of a stored %s at its Arc",
    async (type) => {
      const { key } = await client.arcs.create({
        name: `text_${id.create()}`,
        type,
        source: { mode: "text" },
      });
      const wrapper = await createAsyncSynnaxWrapper({ client });
      await act(async () => {
        render(
          <Code.Provider>
            <Errors.SuspenseBoundary loading={null}>
              <Arc.Suspended arcKey={key}>
                <Arc.Text.Editor />
              </Arc.Suspended>
            </Errors.SuspenseBoundary>
          </Code.Provider>,
          { wrapper },
        );
      });
      await expect
        .poll(modelURI, { timeout: MONACO_TIMEOUT })
        .toMatch(new RegExp(`^arc://${type}/arc:${key}/[^/#]+$`));
    },
  );
});
