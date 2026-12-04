// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import { canvas } from "@synnaxlabs/pluto/ether";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";

import { LinePlot } from "@/feature/lineplot";
import { renderLinePlot } from "@/feature/lineplot/testutil";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { installMissingGPU } from "@/testutil";

const { Content } = LinePlot.TABS[lineplot.TYPE_RESOURCE_ID.type];

beforeAll(Content.preload);

describe("LinePlot tab content", () => {
  describe("when the canvas has no GPU", () => {
    installMissingGPU();

    it("shows a placeholder in place of the plot", async () => {
      const InCanvas = () => (
        <Vis.Canvas>
          <Content />
        </Vis.Canvas>
      );
      await renderLinePlot(InCanvas, { additionalRegistry: canvas.REGISTRY });
      expect(await screen.findByText("GPU required")).toBeDefined();
      expect(
        screen.getByText(
          "Line plots need a GPU to render. Run the Console on a machine with a GPU.",
        ),
      ).toBeDefined();
    });
  });

  describe("keys", () => {
    const pressH = () => {
      fireEvent.keyDown(document.body, { code: "KeyH", key: "h" });
      fireEvent.keyUp(document.body, { code: "KeyH", key: "h" });
    };

    it("should pause and resume live plotting on H", async () => {
      const { key, store } = await renderLinePlot(Content);
      const hold = () =>
        documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.control.hold;
      pressH();
      await waitFor(() => expect(hold()).toBe(true));
      pressH();
      await waitFor(() => expect(hold()).toBe(false));
    });
  });
});
