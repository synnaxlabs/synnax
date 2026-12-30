// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Table } from "@/table";
import { useEdits } from "@/table/edits";
import { useRead } from "@/table/queries";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

describe("useEdits", () => {
  describe("toggleBold", () => {
    it("should leave text alone until its style is loaded", async () => {
      const { key: project } = await client.projects.create({ name: uniqueName("p") });
      const style = await client.textStyles.create({
        name: uniqueName("style"),
        size: 23,
        weight: 400,
      });
      const textStyle = { type: "named", key: style.key } as const;
      const { key } = await client.tables.create({
        project,
        name: "Bold",
        rows: [{ cells: [{ key: "a", config: { variant: "text", textStyle } }] }],
        columns: [{}],
      });
      const reader = createTestClient();
      const Synnax = await createAsyncSynnaxWrapper({ client: reader });
      const wrapper = ({ children }: PropsWithChildren): ReactElement => (
        <Synnax>
          <Table.Suspended tableKey={key}>{children}</Table.Suspended>
        </Synnax>
      );
      const { result } = await renderHookSuspended(
        () => ({
          read: useRead(),
          edits: useEdits({ selected: ["a"], onSelect: () => {} }),
        }),
        { wrapper },
      );
      const config = (): table.CellConfig | undefined =>
        result.current.read()?.rows[0].cells[0].config;
      act(() => result.current.edits.toggleBold());
      expect(config()).toMatchObject({ textStyle });
      await reader.textStyles.retrieve(style.key);
      act(() => result.current.edits.toggleBold());
      expect(config()).toMatchObject({
        textStyle: { type: "fixed", size: 23, weight: 600 },
      });
    });
  });
});
