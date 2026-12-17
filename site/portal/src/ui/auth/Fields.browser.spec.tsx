// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import type { Invited } from "@/server/invitation";
import { Auth } from "@/ui/auth";

// Clerk is the external service the portal signs in through. Its stores hand each page
// a client that answers each step as the test asks.
const clerk = vi.hoisted(() => ({
  loaded: true,
  value: {
    client: {
      signIn: {
        create: vi.fn(),
        attemptFirstFactor: vi.fn(),
        attemptSecondFactor: vi.fn(),
      },
      signUp: {
        create: vi.fn(),
        prepareEmailAddressVerification: vi.fn(),
        attemptEmailAddressVerification: vi.fn(),
      },
    },
  },
}));

vi.mock("@clerk/astro/client", () => {
  const store = <T,>(value: () => T) => ({
    subscribe: (listener: (value: T) => void) => {
      listener(value());
      return () => {};
    },
  });
  return {
    $isLoadedStore: store(() => clerk.loaded),
    $clerkStore: store(() => clerk.value),
    $userStore: store(() => null),
  };
});

const INVITED = {
  invitation: { email: "ada@acme.co" },
  team: { name: "Acme" },
} as Invited;

const PENDING = (): Promise<never> => new Promise(() => {});

const field = (label: string): HTMLInputElement =>
  screen.getByLabelText<HTMLInputElement>(label);

/** Types the text into the field, then presses Enter there. */
const enter = async (label: string, text: string): Promise<void> => {
  await userEvent.type(field(label), text);
  await userEvent.keyboard("{Enter}");
};

describe("Fields", () => {
  // The spec loads no theme, so Lyra's background would read no color to draw with.
  beforeEach(() => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null);
  });

  afterEach(() => {
    cleanup();
    clerk.loaded = true;
    vi.resetAllMocks();
    vi.restoreAllMocks();
  });

  describe("log in", () => {
    it("should log in on Enter in the password field", async () => {
      clerk.value.client.signIn.create.mockImplementation(PENDING);
      render(<Auth.Login target="/" invited={INVITED} />);
      await enter("Password", "hunter22");
      await waitFor(() =>
        expect(clerk.value.client.signIn.create).toHaveBeenCalledWith({
          identifier: "ada@acme.co",
          password: "hunter22",
        }),
      );
    });

    it("should verify the second step on Enter in the code field", async () => {
      clerk.value.client.signIn.create.mockResolvedValue({
        status: "needs_second_factor",
        supportedSecondFactors: [{ strategy: "totp" }],
        prepareSecondFactor: vi.fn(async () => ({})),
      });
      clerk.value.client.signIn.attemptSecondFactor.mockImplementation(PENDING);
      render(<Auth.Login target="/" invited={INVITED} />);
      await enter("Password", "hunter22");
      await waitFor(() =>
        expect(screen.getByText("Two-step verification")).toBeTruthy(),
      );
      await enter("Code", "424242");
      await waitFor(() =>
        expect(clerk.value.client.signIn.attemptSecondFactor).toHaveBeenCalledWith({
          strategy: "totp",
          code: "424242",
        }),
      );
    });

    it("should not log in on Enter before Clerk loads", async () => {
      clerk.loaded = false;
      render(<Auth.Login target="/" invited={INVITED} />);
      await enter("Password", "hunter22");
      expect(clerk.value.client.signIn.create).not.toHaveBeenCalled();
    });
  });

  describe("sign up", () => {
    it("should create the account, then verify the code, on Enter", async () => {
      clerk.value.client.signUp.create.mockResolvedValue({});
      clerk.value.client.signUp.prepareEmailAddressVerification.mockResolvedValue({});
      clerk.value.client.signUp.attemptEmailAddressVerification.mockImplementation(
        PENDING,
      );
      render(<Auth.SignUp target="/" invited={INVITED} />);
      await userEvent.type(field("First name"), "Ada");
      await userEvent.type(field("Last name"), "Lovelace");
      await enter("Password", "hunter22");
      await waitFor(() => expect(screen.getByText("Check your email")).toBeTruthy());
      await enter("Code", "424242");
      await waitFor(() =>
        expect(
          clerk.value.client.signUp.attemptEmailAddressVerification,
        ).toHaveBeenCalledWith({ code: "424242" }),
      );
    });
  });

  describe("reset", () => {
    it("should send the code, then set the password, on Enter", async () => {
      clerk.value.client.signIn.create.mockResolvedValue({
        supportedFirstFactors: [
          { strategy: "reset_password_email_code", emailAddressId: "idn_email" },
        ],
        prepareFirstFactor: vi.fn(async () => ({})),
      });
      clerk.value.client.signIn.attemptFirstFactor.mockImplementation(PENDING);
      render(<Auth.Reset target="/" />);
      await enter("Email", "ada@acme.co");
      await waitFor(() => expect(screen.getByText("Set a new password")).toBeTruthy());
      await userEvent.type(field("Code"), "424242");
      await enter("New password", "hunter22");
      await waitFor(() =>
        expect(clerk.value.client.signIn.attemptFirstFactor).toHaveBeenCalledWith({
          strategy: "reset_password_email_code",
          code: "424242",
          password: "hunter22",
        }),
      );
    });

    it("should not send the code on Enter before Clerk loads", async () => {
      clerk.loaded = false;
      render(<Auth.Reset target="/" />);
      await enter("Email", "ada@acme.co");
      expect(clerk.value.client.signIn.create).not.toHaveBeenCalled();
    });
  });
});
