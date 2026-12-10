// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { license, type Synnax as Client } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { act, render, screen } from "@testing-library/react";
import type { FC } from "react";
import { describe, expect, it, vi } from "vitest";

import { License } from "@/platform/license";
import { TEST_URL } from "@/platform/portal/testutil";
import { Session } from "@/session";
import { createConsoleWrapper, createTestClientWithGrants } from "@/testutil";

const client = createTestClient();

const renderLicense = async (Component: FC, as: Client = client): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: as });
  render(<Component />, { wrapper });
};

describe("License", () => {
  describe("Details", () => {
    it("should show the terms of the license the Core reports", async () => {
      const { license: lic } = await client.license.retrieve();
      if (lic == null) throw new Error("test Core has no license");
      await renderLicense(License.Details);
      expect(await screen.findByText(License.editionLabel(lic))).toBeTruthy();
      expect(screen.getByText(lic.organization)).toBeTruthy();
      expect(screen.getByText(License.describeTerm(lic))).toBeTruthy();
      expect(screen.getByText(String(lic.machines))).toBeTruthy();
      expect(screen.getByText(License.describeChannels(lic))).toBeTruthy();
    });

    it("should show why the license could not be read", async () => {
      const failing = createTestClient();
      vi.spyOn(failing.license, "retrieve").mockRejectedValue(
        new Error("license store unavailable"),
      );
      await renderLicense(License.Details, failing);
      expect(await screen.findByText("Failed to retrieve license")).toBeTruthy();
      expect(
        screen.getByText("Failed to retrieve license: license store unavailable"),
      ).toBeTruthy();
    });
  });

  describe("Details account", () => {
    it("should name the linked account even without a grant on the license", async () => {
      const denied = await createTestClientWithGrants(client);
      const retrieve = vi.spyOn(denied.license, "retrieve");
      const { wrapper } = await createConsoleWrapper({
        client: denied,
        preloadedState: {
          [Session.Account.SLICE_NAME]: {
            ...Session.Account.ZERO_SLICE_STATE,
            link: { secret: "shh", email: "someone@example.com", user: "user_a" },
          },
        },
      });
      render(<License.Details />, { wrapper });
      expect(await screen.findByText("Logged in as someone@example.com")).toBeTruthy();
      expect(screen.getByText("Manage in your account").closest("a")?.href).toBe(
        `${TEST_URL}/`,
      );
      await act(async () => {});
      expect(retrieve).not.toHaveBeenCalled();
    });
  });

  describe("Summary", () => {
    it("should show the edition and term on one line", async () => {
      const { license: lic } = await client.license.retrieve();
      if (lic == null) throw new Error("test Core has no license");
      await renderLicense(License.Summary);
      const term = License.describeTerm(lic).replace(/^./, (c) => c.toLowerCase());
      expect(
        await screen.findByText(`${License.editionLabel(lic)} license, ${term}`),
      ).toBeTruthy();
    });

    it("should keep the case of the month in the term", async () => {
      const info = await client.license.retrieve();
      if (info.license == null) throw new Error("test Core has no license");
      const dated = createTestClient();
      vi.spyOn(dated.license, "retrieve").mockResolvedValue({
        ...info,
        state: "ok",
        license: { ...info.license, exp: 1_803_859_200, maxVersion: undefined },
      });
      await renderLicense(License.Summary, dated);
      const edition = License.editionLabel(info.license);
      expect(
        await screen.findByText(`${edition} license, expires Mar 1, 2027`),
      ).toBeTruthy();
    });

    it("should show the state of a license that is not valid", async () => {
      const info = await client.license.retrieve();
      const expired = createTestClient();
      vi.spyOn(expired.license, "retrieve").mockResolvedValue({
        ...info,
        state: "expired",
      });
      await renderLicense(License.Summary, expired);
      expect(await screen.findByText(license.STATE_MESSAGES.expired)).toBeTruthy();
    });
  });

  describe.each([
    ["Details", License.Details],
    ["Summary", License.Summary],
  ])("%s access", (_, Component) => {
    it("should show the license with a retrieve grant on it", async () => {
      const granted = await createTestClientWithGrants(client, {
        retrieve: [license.RESOURCE_ID],
      });
      const { license: lic } = await client.license.retrieve();
      if (lic == null) throw new Error("test Core has no license");
      await renderLicense(Component, granted);
      expect(
        await screen.findByText(License.editionLabel(lic), { exact: false }),
      ).toBeTruthy();
    });

    it("should neither read nor show the license without a grant on it", async () => {
      const denied = await createTestClientWithGrants(client);
      const retrieve = vi.spyOn(denied.license, "retrieve");
      const { wrapper } = await createConsoleWrapper({ client: denied });
      const { container } = render(
        <>
          <Component />
          mounted
        </>,
        { wrapper },
      );
      await screen.findByText("mounted");
      await act(async () => {});
      expect(container.textContent).toBe("mounted");
      expect(retrieve).not.toHaveBeenCalled();
    });
  });
});
