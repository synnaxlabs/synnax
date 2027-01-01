// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, it } from "vitest";

import { Arc } from "@/feature/arc";
import { describeOpenTab, describePath, renderPane } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";

describeOpenTab({
  type: "arc",
  noun: "arc",
  resourceID: arc.resourceID,
  listItems: Arc.SEARCH_LIST_ITEMS,
});

describePath({
  type: "arc",
  resourceID: arc.resourceID,
  listItems: Arc.SEARCH_LIST_ITEMS,
  create: async (client, args) => await client.arcs.create({ ...args, type: "module" }),
});

describe("arc/search pane", () => {
  const client = createTestClient();

  it("should put the handle of each folder below the root before the handle", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const outer = await client.arcs.folders.create({
      name: uniqueName("outer"),
      parent: root.key,
    });
    const inner = await client.arcs.folders.create({
      name: uniqueName("inner"),
      parent: outer.key,
    });
    const prog = await client.arcs.create({
      name: uniqueName("arc"),
      type: "module",
    });
    await client.arcs.folders.move(
      arc.folder.resourceID(inner.key),
      arc.resourceID(prog.key),
    );
    await renderPane({
      client,
      listItem: Arc.SEARCH_LIST_ITEMS.arc,
      item: createResource(arc.resourceID(prog.key), prog.name),
    });
    await screen.findByRole("button", {
      name: `${outer.handle}.${inner.handle}.${prog.handle}`,
    });
  });
});
