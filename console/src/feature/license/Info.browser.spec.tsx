// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { ClockProvider } from "@synnaxlabs/lyra/hooks";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { License } from "@/feature/license";
import { findPortalLink, HANDOFF_CODE } from "@/feature/license/testutil";
import { License as PlatformLicense } from "@/platform/license";
import { findButton } from "@/platform/modals/testutil";
import { Portal } from "@/platform/portal";
import { createConsoleWrapper, createStatusConsoleWrapper } from "@/testutil";

const renderInfo = async (client: Synnax): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  render(<License.Info />, { wrapper });
};

describe("License.Info", () => {
  afterEach(() => vi.restoreAllMocks());

  it("should show the license of the active Core", async () => {
    const client = createTestClient();
    const { license: lic } = await client.license.retrieve();
    if (lic == null) throw new Error("test Core has no license");
    await renderInfo(client);
    expect(
      await screen.findByText(`${PlatformLicense.editionLabel(lic)} license`),
    ).toBeTruthy();
    expect(treatment(screen.getByText(`License ${lic.jti}`))).toBe("prose");
  });

  it("should show a license near its expiry as expiring", async () => {
    const info = await createTestClient().license.retrieve();
    if (info.license == null) throw new Error("test Core has no license");
    const client = createTestClient();
    const exp = 1_803_859_200;
    vi.spyOn(client.license, "retrieve").mockResolvedValue({
      ...info,
      warning: "",
      license: { ...info.license, edition: "e", exp },
    });
    const { wrapper } = await createConsoleWrapper({ client });
    const clock = (): TimeStamp => TimeStamp.seconds(exp).sub(TimeSpan.days(20));
    render(
      <ClockProvider value={clock}>
        <License.Info />
      </ClockProvider>,
      { wrapper },
    );
    expect(await screen.findByText("Expiring")).toBeTruthy();
  });

  it("should show the Core and Console versions with a v prefix", async () => {
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: {
        ...connection.DEFAULT_STATUS,
        variant: "success",
        message: "Connected",
        details: { ...connection.DEFAULT_STATUS.details, nodeVersion: "1.5.0" },
      },
    });
    render(<License.Info />, { wrapper });
    expect(
      await screen.findByText(/^Core v1\.5\.0( at \S+)?, Console v1\.5\.0$/),
    ).toBeTruthy();
  });

  it("should copy the license diagnostics", async () => {
    const writeText = stubClipboardWriteText();
    const client = createTestClient();
    const info = await client.license.retrieve();
    await renderInfo(client);
    await screen.findByText(/^License /);
    fireEvent.click(findButton("Copy diagnostics"));
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    const copied = JSON.parse(writeText.mock.calls[0][0] as string);
    expect(copied.license.fingerprint).toEqual(info.fingerprint);
    expect(copied.license.state).toBe(info.state);
  });

  it("should copy the host fingerprint and confirm with a checkmark", async () => {
    const writeText = stubClipboardWriteText();
    const client = createTestClient();
    const info = await client.license.retrieve();
    await renderInfo(client);
    const button = findButton("Copy fingerprint");
    await waitFor(() => expect(button.getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(button);
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(Portal.joinFingerprint(info.fingerprint)),
    );
    await waitFor(() =>
      expect(button.querySelector(".lyra-icon--check")).not.toBeNull(),
    );
  });

  it("should offer a new license key from the portal", async () => {
    const client = createTestClient();
    const { fingerprint } = await client.license.retrieve();
    await renderInfo(client);
    const url = new URL(await findPortalLink("Get a new key on the portal"));
    expect(url.searchParams.get("fingerprint")).toBe(fingerprint.join(","));
    expect(url.searchParams.get("handoff")).toMatch(HANDOFF_CODE);
  });
});
