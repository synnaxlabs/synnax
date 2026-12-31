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

import { Auth } from "@/ui/auth";
import { stubBackground } from "@/ui/testutil";

// Clerk is the external service the portal signs in through. Its stores hand Reset a
// client that answers each step as the test asks.
const clerk = vi.hoisted(() => ({
  setActive: vi.fn(async () => {}),
  client: {
    signIn: {
      create: vi.fn(),
      attemptFirstFactor: vi.fn(),
      attemptSecondFactor: vi.fn(),
      prepareSecondFactor: vi.fn(),
    },
  },
}));

vi.mock("@clerk/astro/client", async () =>
  (await import("@/ui/testutil")).createClerkStores(
    () => true,
    () => clerk,
  ),
);

vi.mock("@/ui/api", () => ({ navigate: vi.fn(), reload: vi.fn() }));

const TOTP = { strategy: "totp" };
const PHONE_CODE = {
  strategy: "phone_code",
  phoneNumberId: "idn_phone",
  safeIdentifier: "+1•••55",
};
const BACKUP = { strategy: "backup_code" };

const type = (label: string, value: string): void => {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
};

// Presses a button that has the focus, as a person does.
const press = (text: string): void => {
  const button = screen.getByText(text, { selector: "button" });
  button.focus();
  fireEvent.click(button);
};

const expectFocus = async (label: string): Promise<void> =>
  await waitFor(() =>
    expect(document.activeElement).toBe(screen.getByLabelText(label)),
  );

describe("Reset", () => {
  stubBackground();

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  const reset = async (): Promise<void> => {
    clerk.client.signIn.create.mockResolvedValue({
      supportedFirstFactors: [
        { strategy: "reset_password_email_code", emailAddressId: "idn_email" },
      ],
      prepareFirstFactor: vi.fn(async () => ({})),
    });
    render(<Auth.Reset target="/" />);
    type("Email", "ada@acme.co");
    fireEvent.click(screen.getByText("Send code", { selector: "button" }));
    await waitFor(() => expect(screen.getByText("Set a new password")).toBeTruthy());
    type("Code", "123456");
    type("New password", "correct horse");
    fireEvent.click(
      screen.getByText("Set password and log in", { selector: "button" }),
    );
  };

  it("should ask for the second step of an account that has one", async () => {
    clerk.client.signIn.attemptFirstFactor.mockResolvedValue({
      status: "needs_second_factor",
      supportedSecondFactors: [TOTP],
    });
    clerk.client.signIn.attemptSecondFactor.mockResolvedValue({
      status: "complete",
      createdSessionId: "sess_1",
    });
    await reset();
    await waitFor(() =>
      expect(
        screen.getByText("Enter the code from your authenticator app"),
      ).toBeTruthy(),
    );
    type("Code", "654321");
    fireEvent.click(screen.getByText("Verify", { selector: "button" }));
    await waitFor(() =>
      expect(clerk.setActive).toHaveBeenCalledWith({ session: "sess_1" }),
    );
    expect(clerk.client.signIn.attemptSecondFactor).toHaveBeenCalledWith({
      strategy: "totp",
      code: "654321",
    });
  });

  it("should focus the field with an error at each step", async () => {
    clerk.client.signIn.create.mockResolvedValue({
      supportedFirstFactors: [
        { strategy: "reset_password_email_code", emailAddressId: "idn_email" },
      ],
      prepareFirstFactor: vi.fn(async () => ({})),
    });
    clerk.client.signIn.attemptFirstFactor.mockResolvedValue({
      status: "needs_second_factor",
      supportedSecondFactors: [TOTP],
    });
    render(<Auth.Reset target="/" />);
    press("Send code");
    await expectFocus("Email");
    type("Email", "ada@acme.co");
    press("Send code");
    await screen.findByText("Set a new password");
    type("Code", "123456");
    press("Set password and log in");
    await expectFocus("New password");
    type("New password", "correct horse");
    press("Set password and log in");
    await screen.findByText("Two-step verification");
    press("Verify");
    await expectFocus("Code");
    expect(clerk.client.signIn.attemptSecondFactor).not.toHaveBeenCalled();
  });

  it("should keep the second step when its code fails to send", async () => {
    clerk.client.signIn.attemptFirstFactor.mockResolvedValue({
      status: "needs_second_factor",
      supportedSecondFactors: [PHONE_CODE],
      prepareSecondFactor: vi.fn(async () => {
        throw new Error("Too many requests");
      }),
    });
    clerk.client.signIn.prepareSecondFactor.mockResolvedValue({});
    await reset();
    await waitFor(() => expect(screen.getByText("Too many requests")).toBeTruthy());
    expect(screen.getByText("Enter the code we sent to +1•••55")).toBeTruthy();
    fireEvent.click(screen.getByText("Send a new code"));
    await waitFor(() =>
      expect(clerk.client.signIn.prepareSecondFactor).toHaveBeenCalledWith({
        strategy: "phone_code",
        phoneNumberId: "idn_phone",
      }),
    );
    await waitFor(() => expect(screen.queryByText("Too many requests")).toBeNull());
  });

  it("should clear a failed code when a new code is sent", async () => {
    clerk.client.signIn.attemptFirstFactor.mockResolvedValue({
      status: "needs_second_factor",
      supportedSecondFactors: [PHONE_CODE],
      prepareSecondFactor: vi.fn(async () => ({})),
    });
    clerk.client.signIn.attemptSecondFactor.mockResolvedValue({
      status: "needs_second_factor",
    });
    clerk.client.signIn.prepareSecondFactor.mockRejectedValue(
      new Error("Too many requests"),
    );
    await reset();
    await waitFor(() =>
      expect(screen.getByText("Enter the code we sent to +1•••55")).toBeTruthy(),
    );
    type("Code", "000000");
    fireEvent.click(screen.getByText("Verify", { selector: "button" }));
    await waitFor(() =>
      expect(screen.getByText("That code did not work")).toBeTruthy(),
    );
    fireEvent.click(screen.getByText("Send a new code"));
    await waitFor(() => expect(screen.getByText("Too many requests")).toBeTruthy());
    expect(screen.queryByText("That code did not work")).toBeNull();
  });

  it("should clear a failed send when the user picks a backup code", async () => {
    clerk.client.signIn.attemptFirstFactor.mockResolvedValue({
      status: "needs_second_factor",
      supportedSecondFactors: [PHONE_CODE, BACKUP],
      prepareSecondFactor: vi.fn(async () => {
        throw new Error("Too many requests");
      }),
    });
    await reset();
    await waitFor(() => expect(screen.getByText("Too many requests")).toBeTruthy());
    fireEvent.click(screen.getByText("Use a backup code"));
    await waitFor(() =>
      expect(screen.getByText("Enter one of your backup codes")).toBeTruthy(),
    );
    expect(screen.queryByText("Too many requests")).toBeNull();
  });
});
