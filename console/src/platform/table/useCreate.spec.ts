// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Synnax, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Table } from "@/platform/table";
import {
  createProject,
  createProjectHarness,
  describeUseCreate,
} from "@/platform/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";

const client: Synnax = createTestClient();

describeUseCreate("table useCreate", {
  useCreate: Table.useCreate,
  retrieve: async (client, key) => await client.tables.retrieve(key),
  resourceID: table.resourceID,
  defaultName: "Table",
  selectsProject: true,
});

describe("table useCreate session seeding", () => {
  it("seeds the table session state with editable=true", async () => {
    const harness = await createProjectHarness(client, await createProject(client));
    const { result } = renderHook(() => Table.useCreate(), {
      wrapper: harness.wrapper,
    });
    const key = uuid.create();
    await act(async () => {
      result.current({ key, name: "Editable" });
    });
    await waitFor(() =>
      expect(
        documentIn(harness.store.getState()[Session.Table.SLICE_NAME], key)?.editable,
      ).toBe(true),
    );
  });
});
