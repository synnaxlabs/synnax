// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Invited } from "@/server/invitation";
import { Auth } from "@/ui/auth";
import { stubBackground } from "@/ui/testutil";

// Clerk is the external service the portal signs in through. Its stores hand Login a
// client that answers each sign-in step as the test asks.
const clerk = vi.hoisted(() => ({
  client: { signIn: { create: vi.fn(), authenticateWithRedirect: vi.fn() } },
}));

vi.mock("@clerk/astro/client", async () =>
  (await import("@/ui/testutil")).createClerkStores(
    () => true,
    () => clerk,
  ),
);

const EMAIL_CODE = {
  strategy: "email_code",
  emailAddressId: "idn_email",
  safeIdentifier: "a•••@acme.co",
};
const BACKUP_CODE = { strategy: "backup_code" };

const INVITED = {
  invitation: { email: "ada@acme.co" },
  team: { name: "Acme" },
} as Invited;

const email = (): HTMLInputElement =>
  screen.getByDisplayValue<HTMLInputElement>("ada@acme.co");

describe("Login", () => {
  stubBackground();

  afterEach(() => {
    cleanup();
    clerk.client.signIn.create.mockReset();
  });

  it("should keep an invited address fixed and visible to password managers", () => {
    render(<Auth.Login target="/" invited={INVITED} />);
    const input = email();
    expect(input.readOnly).toBe(true);
    expect(input.disabled).toBe(false);
    expect(input.autocomplete).toBe("username");
  });

  it("should announce why the login failed", async () => {
    clerk.client.signIn.create.mockRejectedValue(new Error("Clerk is down"));
    render(<Auth.Login target="/" invited={INVITED} />);
    fireEvent.change(screen.getByLabelText("Password"), {
      target: { value: "hunter2" },
    });
    fireEvent.click(screen.getByText("Log in", { selector: "button" }));
    expect((await screen.findByRole("alert")).textContent).toBe("Clerk is down");
  });

  it("should announce the failure of the newest attempt", async () => {
    clerk.client.signIn.create.mockRejectedValue(new Error("Clerk is down"));
    clerk.client.signIn.authenticateWithRedirect.mockRejectedValue(
      new Error("Google is down"),
    );
    render(<Auth.Login target="/" invited={INVITED} />);
    fireEvent.change(screen.getByLabelText("Password"), {
      target: { value: "hunter2" },
    });
    fireEvent.click(screen.getByText("Log in", { selector: "button" }));
    await screen.findByText("Clerk is down");
    fireEvent.click(screen.getByRole("button", { name: /Continue with Google/ }));
    expect(screen.queryByRole("alert")).toBeNull();
    expect((await screen.findByRole("alert")).textContent).toBe("Google is down");
  });

  it("should tell a visitor at login that accounts get release notes", () => {
    render(<Auth.Login target="/" invited={null} />);
    expect(
      screen.getByText(
        "We email you our release notes. You can unsubscribe at any time.",
      ),
    ).toBeTruthy();
  });

  it("should not log in again while the first attempt is loading", async () => {
    clerk.client.signIn.create.mockReturnValue(new Promise(() => {}));
    render(<Auth.Login target="/" invited={INVITED} />);
    fireEvent.change(screen.getByLabelText("Password"), {
      target: { value: "hunter2" },
    });
    const submit = screen.getByText("Log in", { selector: "button" });
    fireEvent.click(submit);
    await waitFor(() => expect(submit.getAttribute("aria-disabled")).toBe("true"));
    fireEvent.click(submit);
    expect(clerk.client.signIn.create).toHaveBeenCalledTimes(1);
  });

  describe("second step", () => {
    const logIn = async (): Promise<ReturnType<typeof vi.fn>> => {
      const prepareSecondFactor = vi.fn(async () => ({}));
      clerk.client.signIn.create.mockResolvedValue({
        status: "needs_second_factor",
        supportedSecondFactors: [BACKUP_CODE, EMAIL_CODE],
        prepareSecondFactor,
      });
      render(<Auth.Login target="/" invited={INVITED} />);
      fireEvent.change(screen.getByLabelText("Password"), {
        target: { value: "hunter2" },
      });
      fireEvent.click(screen.getByText("Log in", { selector: "button" }));
      await waitFor(() =>
        expect(screen.getByText("Two-step verification")).toBeTruthy(),
      );
      return prepareSecondFactor;
    };

    it("should send the emailed code and say where it went", async () => {
      const prepare = await logIn();
      expect(prepare).toHaveBeenCalledWith({
        strategy: "email_code",
        emailAddressId: "idn_email",
      });
      expect(screen.getByText("Enter the code we sent to a•••@acme.co")).toBeTruthy();
    });

    it("should switch to a backup code when the user asks", async () => {
      await logIn();
      fireEvent.click(screen.getByText("Use a backup code"));
      expect(screen.getByText("Enter one of your backup codes")).toBeTruthy();
      expect(screen.queryByText("Use a backup code")).toBeNull();
    });
  });
});
