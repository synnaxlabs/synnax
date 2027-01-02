// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Backups } from "@/feature/cluster/Backups";
import { createCluster, type Member } from "@/feature/cluster/members";
import { createIdleLink, deleteMade } from "@/platform/core-link/testutil";
import { Modals } from "@/platform/modals";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();
const NOW = TimeStamp.now();
const DAILY: link.Backups = { interval: TimeSpan.days(1), keep: 7 };

const memberOf = (
  links: link.Link[],
  backups: Record<link.Key, { message: string; description: string }>,
): Member => {
  const { members } = createCluster({
    here: { name: "Test control" },
    reading: {
      report: {
        links,
        failed: [],
        delays: {},
        backups: Object.fromEntries(
          Object.entries(backups).map(([key, text]) => [
            key,
            status.create<typeof link.backup.statusDetailsZ>({
              ...text,
              key,
              name: "Turbine hall",
              variant: "error",
              time: NOW,
              details: link.backup.statusDetailsZ.parse({ link: key }),
            }),
          ]),
        ),
      },
      error: null,
    },
    isConnected: true,
    links,
    readings: {},
  });
  return members[1];
};

describe("Backups", () => {
  it("should say why backups fail, and edit the link that makes them", async () => {
    const names = [uniqueName("Hall"), uniqueName("Hall_spare")];
    onTestFinished(async () => await deleteMade(client, names));
    const made = await Promise.all(
      names.map(async (name) => await createIdleLink(client, name)),
    );
    // Both links lead to one Core. The first is up and stands for it in the picture.
    const cluster = uuid.create();
    const links = made.map((l, i) => {
      const state: link.State = i === 0 ? "connected" : "disconnected";
      return {
        ...l,
        backups: i === 0 ? undefined : DAILY,
        status: status.create<typeof link.statusDetailsZ>({
          key: l.key,
          name: l.name,
          variant: "info",
          message: state,
          time: NOW,
          details: link.statusDetailsZ.parse({ link: l.key, state, cluster }),
        }),
      };
    });
    const [first, spare] = links;
    const member = memberOf(links, {
      [spare.key]: { message: "Not allowed", description: "Ask an Owner." },
    });
    const { wrapper } = await createConsoleWrapper({ client });
    render(
      <>
        <Backups
          member={member}
          link={first}
          links={links}
          hereName="Test control"
          now={NOW}
        />
        <Modals.Stack />
      </>,
      { wrapper },
    );
    expect(member.key).toBe(first.key);
    screen.getByText("Every day, the last 7");
    screen.getByText("Not allowed");
    screen.getByText("Ask an Owner.");
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    await waitFor(() => screen.getByText(`Back up ${spare.name}`));
  });

  it("should not say that there is no backup when it does not know", async () => {
    const l = await createIdleLink(client, uniqueName("Hall"));
    onTestFinished(async () => await deleteMade(client, [l.name]));
    const of = { ...l, backups: DAILY };
    const { wrapper } = await createConsoleWrapper({ client });
    render(
      <Backups
        member={memberOf([of], {})}
        link={of}
        links={[of]}
        hereName="Test control"
        now={NOW}
      />,
      { wrapper },
    );
    screen.getByText("Not reported");
    expect(screen.queryByText("None yet")).toBeNull();
  });
});
