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

// Clerk is the external service the portal signs up through.
const clerk = vi.hoisted(() => ({
  client: {
    signUp: {
      create: vi.fn(async () => ({})),
      prepareEmailAddressVerification: vi.fn(async () => ({})),
      attemptEmailAddressVerification: vi.fn(),
    },
  },
}));

vi.mock("@clerk/astro/client", async () =>
  (await import("@/ui/testutil")).createClerkStores(
    () => true,
    () => clerk,
  ),
);

const INVITED = {
  invitation: { email: "ada@acme.co" },
  team: { name: "Acme" },
} as Invited;

const email = (): HTMLInputElement =>
  screen.getByDisplayValue<HTMLInputElement>("ada@acme.co");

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

describe("SignUp", () => {
  stubBackground();

  afterEach(cleanup);

  it("should keep an invited address fixed and visible to password managers", () => {
    render(<Auth.SignUp target="/" invited={INVITED} />);
    const input = email();
    expect(input.readOnly).toBe(true);
    expect(input.disabled).toBe(false);
    expect(input.autocomplete).toBe("username");
  });

  it("should focus the first field with an error at each step", async () => {
    render(<Auth.SignUp target="/" invited={INVITED} />);
    fireEvent.change(screen.getByLabelText("First name"), { target: { value: "Ada" } });
    press("Create account");
    await expectFocus("Last name");
    fireEvent.change(screen.getByLabelText("Last name"), {
      target: { value: "Lovelace" },
    });
    fireEvent.change(screen.getByLabelText("Password"), {
      target: { value: "correct horse" },
    });
    press("Create account");
    await screen.findByText("Check your email");
    press("Verify");
    await expectFocus("Code");
    const { attemptEmailAddressVerification } = clerk.client.signUp;
    expect(attemptEmailAddressVerification).not.toHaveBeenCalled();
  });

  it("should tell the visitor that the account gets release notes", () => {
    render(<Auth.SignUp target="/" invited={null} />);
    expect(
      screen.getByText(
        "We email you our release notes. You can unsubscribe at any time.",
      ),
    ).toBeTruthy();
  });
});
