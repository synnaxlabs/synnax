// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Panel } from "@synnaxlabs/pluto";
import { fireEvent, screen, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Download } from "@/feature/lineplot/download";
import { createPreloadedState, renderLinePlot } from "@/feature/lineplot/testutil";
import { findDownloadDialog } from "@/platform/framer/testutil";

const DownloadButton = (): ReactElement => {
  const { key } = Panel.useTabResource();
  const download = Download.usePlot(key);
  return <button onClick={download}>Download plot</button>;
};

describe("Download.usePlot", () => {
  it.each([false, true])(
    "should start with the last hour for a plot with no ranges when breaks hidden is %s",
    async (hidden) => {
      await renderLinePlot(DownloadButton, {
        linePlot: { ranges: [] },
        preloadedState: (key) =>
          createPreloadedState(key, { breaks: { hidden, open: [] } }),
      });
      fireEvent.click(screen.getByRole("button", { name: "Download plot" }));
      const dialog = await findDownloadDialog();
      expect(within(dialog).getByPlaceholderText("Other")).toBeTruthy();
    },
  );
});
