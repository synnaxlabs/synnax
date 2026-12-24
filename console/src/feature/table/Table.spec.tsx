// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { aether, canvas } from "@synnaxlabs/pluto/ether";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Table } from "@/feature/table";
import {
  createCellGrid,
  createPreloadedState,
  preloadTab,
  renderTable,
} from "@/feature/table/testutil";
import { Vis } from "@/platform/vis";
import {
  createControlRegistry,
  inPointer,
  POINTER_REGISTRY,
} from "@/platform/vis/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import {
  findIconButton,
  getIconButton,
  installMissingGPU,
  queryIconButton,
} from "@/testutil";

const { Content } = Table.TABS[table.TYPE_RESOURCE_ID.type];

await preloadTab();

const stubStateZ = z.looseObject({});

class TableStub extends aether.Composite<typeof stubStateZ> {
  override schema = stubStateZ;
}

describe("Table tab content", () => {
  describe("control", () => {
    const renderContent = async (editable: boolean, ...channels: number[]) => {
      const { key, store } = await renderTable(inPointer(Content), {
        table: createCellGrid(),
        preloadedState: (key) => createPreloadedState(key, { editable }),
        additionalRegistry: {
          ...POINTER_REGISTRY,
          ...createControlRegistry(...channels),
          Table: TableStub,
        },
      });
      await findIconButton(document.body, editable ? "edit-off" : "edit");
      return {
        editable: () =>
          documentIn(store.getState()[Session.Table.SLICE_NAME], key)?.editable,
      };
    };

    const toggle = () => queryIconButton(document.body, "circle");

    it("offers no control of a table that sends no command", async () => {
      await renderContent(false);
      expect(toggle()).toBeNull();
    });

    it("leaves edit mode when it takes control, and allows no edit until it returns it", async () => {
      const { editable } = await renderContent(true, 1);
      fireEvent.click(await findIconButton(document.body, "circle"));
      await waitFor(() => expect(editable()).toBe(false));
      const edit = await findIconButton(document.body, "edit");
      expect(edit.getAttribute("aria-disabled") ?? edit.disabled).toBeTruthy();
      fireEvent.click(getIconButton(document.body, "circle"));
      await waitFor(() => expect(edit.disabled).toBe(false));
    });
  });

  describe("when the canvas has no GPU", () => {
    installMissingGPU();

    it("shows a placeholder in place of the table", async () => {
      const InCanvas = () => (
        <Vis.Canvas>
          <Content />
        </Vis.Canvas>
      );
      await renderTable(InCanvas, { additionalRegistry: canvas.REGISTRY });
      expect(await screen.findByText("GPU required")).toBeDefined();
      expect(
        screen.getByText(
          "Tables need a GPU to render. Run the Console on a machine with a GPU.",
        ),
      ).toBeDefined();
    });
  });
});
