// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type user } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { CoreLink } from "@/feature/core-link";
import { CoreScope } from "@/platform/core-scope";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

// Other specs leave links on the shared Core, so this shows the reasons of one Core.
const Reason = ({ core }: { core: string }): ReactElement[] =>
  CoreScope.useAway()
    .filter((a) => a.core === core)
    .map(({ reason }) => <span key={reason}>{reason}</span>);

describe("CoreLink.Partners", () => {
  let made: link.Link;
  let there: user.User;
  let secret: string;
  const cluster = uuid.create();

  beforeEach(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    ({ key: secret } = await client.secrets.create({
      name: uniqueName("Rig API key"),
      source: "stored",
      value: "key",
    }));
    there = await client.users.create({
      name: uniqueName("Rig"),
      role: (await client.access.roles.retrieve({}))[0].key,
    });
    // This Core only waits for the other one, so it writes no status of its own later.
    made = await client.links.create({
      name: there.name,
      route: { type: "answer", user: there.key },
      secret,
    });
  });

  afterEach(async () => {
    cleanup();
    await client.links.delete(made.key);
  });

  const away = (): RegExp => new RegExp(`No connection to ${made.name} since`);

  const report = async (state: link.State): Promise<void> => {
    const isUp = state === "connected";
    await client.statuses.set({
      variant: isUp ? "success" : "warning",
      message: isUp ? "Connected" : "Not connected",
      name: made.name,
      time: TimeStamp.now(),
      owner: link.resourceID(made.key),
      details: { link: made.key, state, cluster },
    });
  };

  const renderReason = async (): Promise<void> => {
    // A client of its own: the one that writes learns of each status at once.
    const { wrapper } = await createConsoleWrapper({ client: createTestClient() });
    render(
      <CoreLink.Partners>
        <Reason core={cluster} />
      </CoreLink.Partners>,
      { wrapper },
    );
  };

  it("should call no Core away after a link went down and up twice", async () => {
    await report("disconnected");
    await renderReason();
    await screen.findByText(away());
    for (const state of ["connected", "disconnected", "connected"] as const)
      await act(async () => await report(state));
    await waitFor(() => expect(screen.queryByText(away())).toBeNull());
  });

  it("should ask for an update of a Core of another release", async () => {
    await report("other_release");
    await renderReason();
    await screen.findByText(
      `${made.name} runs another release. Update the older Core.`,
    );
  });

  it("should show the last state when it changes while the Console asks", async () => {
    await report("disconnected");
    const drawn = renderReason();
    for (let i = 0; i < 10; i++)
      await report(i % 2 === 0 ? "connected" : "disconnected");
    await drawn;
    await screen.findByText(away());
    await act(async () => await report("connected"));
    await waitFor(() => expect(screen.queryByText(away())).toBeNull());
  });
});
