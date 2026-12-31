// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Table } from "@/table";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

describe("useSingleDispatch", () => {
  it("should keep a merged cell whole when a column goes inside it", async () => {
    const { key: project } = await client.projects.create({ name: uniqueName("p") });
    const template = Table.Cell.defaultConfig("text");
    const { key } = await client.tables.create({
      project,
      name: "Merged",
      rows: [
        { cells: ["a", "b"].map((key) => ({ key, merge: "title", config: template })) },
      ],
      columns: [{}, {}],
    });
    const Synnax = await createAsyncSynnaxWrapper({ client });
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Synnax>
        <Table.Suspended tableKey={key}>{children}</Table.Suspended>
      </Synnax>
    );
    const { result } = await renderHookSuspended(
      () => ({ read: Table.useRead(), dispatch: Table.useSingleDispatch() }),
      { wrapper },
    );
    const cellTemplate = { key: "new", config: template, borders: {} };
    act(() =>
      result.current.dispatch(table.addCol({ index: 1, size: 100, cellTemplate })),
    );
    const cells = result.current.read()?.rows[0].cells ?? [];
    expect(cells.map(({ merge }) => merge)).toEqual(["title", "title", "title"]);
  });
});
