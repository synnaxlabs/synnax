// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/client";

import { capture, fixtures } from "@/index";

import { addLabels, createPhases, labelTests } from "./common/coldflow";

export const viewport = { width: 1280, height: 800 };

const CAMPAIGN = "LOX coldflow campaign";
const LEAK_CHECK = "OX leak check";
const REVIEWED = "Coldflow 11";

/**
 * Still for the hero of docs page `reference/ranges`: the Ranges toolbar lists the TPC
 * stand's running coldflow campaign, its starred ranges, and its recent tests, next to
 * the Review panel, which plots Coldflow 11 with its phases drawn as child ranges.
 */
export default async (session: capture.CaptureSession): Promise<void> => {
  const world = await fixtures.testStand({ now: () => session.now() });
  const client = fixtures.connect();
  try {
    const { page } = session;
    const tests = await labelTests(client);
    const first = tests[0].timeRange.start;
    // The campaign has no end, so it stays in progress.
    const campaign = await client.ranges.create({
      name: CAMPAIGN,
      timeRange: new TimeRange(first.sub(TimeSpan.minutes(12)), TimeStamp.MAX),
    });
    await addLabels(campaign, ["LOX"]);
    const leakCheck = await client.ranges.create({
      name: LEAK_CHECK,
      timeRange: new TimeRange(
        first.sub(TimeSpan.minutes(9)),
        first.sub(TimeSpan.minutes(3)),
      ),
    });
    await addLabels(leakCheck, ["LOX", "Nominal"]);

    await createPhases(client, tests[tests.length - 1]);

    // The hero crops the window just below the tab of the temperature plot.
    const review = (await client.panels.retrieve({ searchTerm: "Review" })).find(
      (p) => p.name === "Review",
    );
    if (review == null) throw new Error("the TPC world has no Review panel");
    const resized = await client.panels.dispatch(
      review.key,
      panel.resizeSplit({ split: 2, size: 0.687 }),
    );
    if (!resized) throw new Error("the Review panel is not cached");

    await capture.logIn(session, world.project);
    await session.click(page.getByText("Review", { exact: true }).first());
    await session.waitFor(page.locator(".pluto-line-plot:visible").first());
    await session.settle(1500);
    // Recent lists every test, so only the ranges under review get a star.
    for (const name of [CAMPAIGN, REVIEWED]) {
      const item = page.getByRole("listitem", { name, exact: true }).first();
      await session.waitFor(item);
      await capture.contextMenu(
        session,
        item.getByText(name, { exact: true }).first(),
        "Favorite",
      );
      session.endZoom();
      await session.settle(300);
    }
    await capture.openToolbar(session, "range");
    const toolbar = page.locator(".console-nav__drawer.lyra--location-left").first();
    await session.waitFor(toolbar.getByText(REVIEWED, { exact: true }).first());
    await session.moveTo(capture.NAV_PARK);
    // The plots redraw at their new size on wall time, which virtual ticks outrun.
    await session.settleWall(1500);
    await session.settle(1200);
    await session.still("window");
  } finally {
    await client.close();
    await world.stop();
  }
};
