// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient, waitForStreamLive } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { Modals } from "@/platform/modals";
import { Notifications } from "@/platform/notifications";
import { createConsoleWrapper, installPortalRoot } from "@/testutil";

const client = createTestClient();
// Writes slaves as the Driver does, so the client under test receives them from the
// change stream.
const driver = createTestClient();

const Listener = (): null => {
  EtherCAT.Slave.useListenForChanges();
  return null;
};

describe("EtherCAT.Slave.NOTIFICATIONS", () => {
  installPortalRoot();

  it("should open the typed configure form from the connect notice", async () => {
    const { wrapper } = await createConsoleWrapper({ client });
    render(
      <>
        <Listener />
        <Notifications.Feed notifications={EtherCAT.Slave.NOTIFICATIONS} />
        <Modals.Stack />
      </>,
      { wrapper },
    );
    await waitForStreamLive(client.connection);
    const rack = await driver.racks.create({ name: uniqueName("ethercat_rack") });
    const slave = await createSlave(driver, await createMaster(driver, rack.key));
    // Other specs share the Core, and their slaves also give notices. These can push
    // the notice of this slave past the cards that the feed shows.
    const notice = await waitFor(() => {
      const more = screen.queryByText(/^\+\d+ more$/);
      if (more != null) fireEvent.click(more);
      const card = screen.getByText(slave.name).closest<HTMLElement>("[role='status']");
      if (card == null) throw new Error("no notice for the slave");
      return card;
    });
    expect(within(notice).getByText("EtherCAT slave connected")).toBeTruthy();
    const configure = within(notice).getByText("Configure");
    await act(async () => fireEvent.click(configure));
    expect(await screen.findByDisplayValue(slave.name)).toBeTruthy();
  });
});
