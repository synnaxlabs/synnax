// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { ICD } from "@/feature/icd";

const client = createTestClient();

describe("ICD.TABS restore", () => {
  it("should number a restored ICD whose name another one took", async () => {
    const { restore } = ICD.TABS[icd.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const { key: project } = await client.projects.create({ name: uniqueName("to") });
    const { key } = await client.icds.create({ project, name: "taken", messages: [] });
    await client.icds.retrieve(key);
    await client.icds.delete(key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.icds.watch(key).getCached())).toBe(true),
    );
    await client.icds.create({ project, name: "taken", messages: [] });
    await restore({ client, project, resource: icd.resourceID(key) });
    const restored = await createTestClient().icds.retrieve(key);
    expect(restored.name).toEqual("taken (1)");
  });
});
