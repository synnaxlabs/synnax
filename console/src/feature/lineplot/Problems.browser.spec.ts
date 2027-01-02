// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  connection,
  DataType,
  lineplot,
  type ranger,
  type Synnax,
} from "@synnaxlabs/client";
import { createTestClientWithRole } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen } from "@testing-library/react";
import { createElement, type ReactElement } from "react";
import { beforeEach, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { LinePlot } from "@/feature/lineplot";
import {
  client,
  createPreloadedState,
  createStubRegistry,
  renderLinePlot,
} from "@/feature/lineplot/testutil";
import { inPointer, opacityOf } from "@/platform/vis/testutil";
import { getBySelector } from "@/testutil";

const { Content } = LinePlot.TABS[lineplot.TYPE_RESOURCE_ID.type];
await Content.preload();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};
const LAST_MINUTE: ranger.Ref = {
  variant: "window",
  window: { variant: "dynamic", timeSpan: TimeSpan.minutes(1).nanoseconds },
};
const COUNT = "1 data problem";
const CAUSE = /No new data/;
const TIMEOUT = { timeout: 5000 };

// The part of a tab that shows the toolbar while the pointer is on it. A plain parent
// keeps it from growing with the page.
const Tab = (): ReactElement =>
  createElement(
    "div",
    null,
    createElement(
      "div",
      { className: "lyra-tabs__content", style: { width: 700, height: 400 } },
      createElement(Content),
    ),
  );

interface Options {
  legendHidden?: boolean;
  /** How many lines each y axis has, each on a channel that the Core deleted. */
  deleted?: { y1: number; y2?: number };
  as?: Synnax;
}

/** Renders a plot of one line whose channel stopped, or of lines that lost theirs. */
const setup = async ({
  legendHidden = false,
  deleted,
  as,
}: Options = {}): Promise<void> => {
  const { y1, y2 = 0 } = deleted ?? { y1: 1 };
  const channels = await client.channels.create(
    Array.from({ length: y1 + y2 }, () => ({
      name: uniqueName("pressure"),
      dataType: DataType.FLOAT32,
      virtual: true,
    })),
  );
  const keys = channels.map(({ key }) => key);
  await renderLinePlot(inPointer(Tab), {
    linePlot: {
      channels: { y1: keys.slice(0, y1), y2: keys.slice(y1) },
      ranges: [LAST_MINUTE],
      legend: { hidden: legendHidden },
    },
    additionalRegistry: createStubRegistry({
      loss: deleted == null ? "stale" : "deleted",
    }),
    preloadedState: (key) => createPreloadedState(key),
    visible: true,
    connectionStatus: CONNECTED,
    as,
  });
  if (deleted != null) await client.channels.delete(keys);
};

const findCount = async (): Promise<HTMLElement> =>
  await screen.findByRole("button", { name: COUNT }, TIMEOUT);

/** @returns whether a person sees the count. */
const isSeen = (): boolean =>
  opacityOf(screen.getByRole("button", { name: COUNT })) === 1;

const reasons = (): number => document.querySelectorAll(".pluto-problem-reason").length;

describe("LinePlot problems", () => {
  // The pointer can rest where the count mounts, from the spec before this one.
  beforeEach(async () => await userEvent.unhover(document.body));

  it("should show and hide the count with the toolbar while the legend shows", async () => {
    await setup();
    await findCount();
    await expect.poll(isSeen).toBe(false);
    await userEvent.hover(getBySelector(document.body, ".lyra-tabs__content"), {
      position: { x: 350, y: 300 },
    });
    await expect.poll(isSeen).toBe(true);
    await userEvent.unhover(document.body);
    await expect.poll(isSeen).toBe(false);
  });

  it("should keep the count while the legend is hidden", async () => {
    await setup({ legendHidden: true });
    await findCount();
    expect(document.querySelector(".pluto-legend")).toBeNull();
    await expect.poll(isSeen).toBe(true);
  });

  it.each([
    ["can edit the plot", async () => client],
    ["cannot", async () => await createTestClientWithRole(client, "Viewer")],
  ])("should say why to a person who %s", async (_, connect) => {
    await setup({ as: await connect() });
    await findCount();
    await userEvent.hover(getBySelector(document.body, ".pluto-legend-entry"));
    await expect.poll(reasons, TIMEOUT).toBe(1);
  });

  it.each([
    ["no axis for one line", { y1: 1 }, "1"],
    ["no axis for two lines on one axis", { y1: 2 }, "2"],
    ["each axis of two", { y1: 1, y2: 1 }, "Y1, Y22"],
  ])(
    "should say once that a channel was deleted, and name %s",
    async (_, deleted, text) => {
      await setup({ deleted });
      await userEvent.click(await findCount());
      const line = await screen.findByRole(
        "button",
        { name: /Deleted channel/ },
        TIMEOUT,
      );
      await expect.poll(() => line.textContent).toBe(`Deleted channel${text}`);
    },
  );

  it("should keep the count while its list is open", async () => {
    await setup();
    const count = await findCount();
    await userEvent.hover(getBySelector(document.body, ".lyra-tabs__content"), {
      position: { x: 350, y: 300 },
    });
    await userEvent.click(count);
    await screen.findByRole("button", { name: CAUSE }, TIMEOUT);
    await userEvent.unhover(document.body);
    // The rest of the toolbar fades out, which would take the count with it.
    const [buttons] = getBySelector(document.body, ".console-controls").children;
    await expect.poll(() => opacityOf(buttons)).toBe(0);
    expect(isSeen()).toBe(true);
    await userEvent.keyboard("{Escape}");
    await expect.poll(() => screen.queryByRole("button", { name: CAUSE })).toBeNull();
    // The count holds the focus again, which keeps the toolbar up too.
    act(() => count.blur());
    await expect.poll(isSeen).toBe(false);
  });
});
