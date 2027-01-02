// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor, within } from "@testing-library/react";
import { assert, describe, expect, it, onTestFinished } from "vitest";

import { Backups } from "@/feature/cluster/Backups";
import { createCluster, retrieveReport } from "@/feature/cluster/members";
import { CoreLink } from "@/platform/core-link";
import {
  awaitConnected,
  createBackup,
  createLinkToItself,
  deleteMade,
} from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { clickAndSettle, createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const createLive = async (): Promise<link.Link> => {
  const name = uniqueName("Hall");
  onTestFinished(async () => await deleteMade(client, [name]));
  const { key } = await createLinkToItself(client, name, "Viewer with backups");
  return await awaitConnected(client, key);
};

/** Renders the backups of the Core of a link, from what this Core reports. */
const renderBackups = async (key: link.Key): Promise<void> => {
  const report = await retrieveReport(client);
  const of = report.links.find((l) => l.key === key);
  assert(of != null);
  const { members } = createCluster({
    here: { name: "Test control" },
    reading: { report: { ...report, links: [of] }, error: null },
    isConnected: true,
    links: [of],
    readings: {},
  });
  const { wrapper } = await createConsoleWrapper({ client });
  render(
    <>
      <Backups
        member={members[1]}
        link={of}
        links={[of]}
        hereName="Test control"
        now={TimeStamp.now()}
      />
      <Modals.Stack />
    </>,
    { wrapper },
  );
};

describe("Backups of a linked Core", () => {
  it("should offer to keep backups of a Core that has none", async () => {
    const { key, name } = await createLive();
    await renderBackups(key);
    screen.getByText("On Test control");
    screen.getByText("None");
    await clickAndSettle("Keep backups");
    await screen.findByText(`Back up ${name}`);
  });

  it("should say when the last one was made, and list those of that Core", async () => {
    const before = uniqueName("Hall");
    onTestFinished(async () => await deleteMade(client, [before]));
    const { all } = await createBackup(client, before);
    const { key, name } = await createLive();
    const backups: link.Backups = { interval: TimeSpan.days(1), keep: 100 };
    await client.links.dispatch(key, link.set({ path: ["backups"], value: backups }));
    await waitFor(async () => {
      const { backups: reported } = await retrieveReport(client);
      expect(reported[key]?.details.last).toBeDefined();
    });
    await renderBackups(key);
    screen.getByText("Every day, the last 100");
    expect(screen.queryByText("None yet")).toBeNull();
    expect(screen.queryByText("Not reported")).toBeNull();
    await clickAndSettle(CoreLink.showBackupsLabel(all.length));
    const dialog = await screen.findByRole("dialog");
    within(dialog).getByText(new RegExp(name));
    expect(await within(dialog).findAllByRole("option")).toHaveLength(all.length);
  });
});
