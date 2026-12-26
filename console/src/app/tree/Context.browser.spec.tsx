// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { project, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Tree as App } from "@/app/tree";
import { Tree } from "@/platform/tree";
import { findTreeRow, queryTreeRootDrop } from "@/platform/tree/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

describe("app tree context", () => {
  it("should give the Projects tree no drop area below the rows", async () => {
    const p = await client.projects.create({ name: uniqueName("project") });
    const { wrapper } = await createConsoleWrapper({ client });
    render(
      <Haul.Provider>
        <App.Context>
          <Tree.Tree
            root={project.TYPE_RESOURCE_ID}
            listRoot={(c) => [
              Tree.createSource(
                c.projects,
                query.keysRequest([p.key]),
                Tree.toResource("project"),
              ),
            ]}
          />
        </App.Context>
      </Haul.Provider>,
      { wrapper },
    );
    await findTreeRow(p.name);
    expect(queryTreeRootDrop()).toBeNull();
  });
});
