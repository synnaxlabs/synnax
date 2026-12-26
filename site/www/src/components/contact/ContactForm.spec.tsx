// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ContactForm } from "@/components/contact/ContactForm";

const ENDPOINT = "https://formspree.io/f/mgegebvq";
const FAILURE = "Something went wrong. Please try again later.";

const FIELDS = {
  name: "Gaal Dornik",
  email: "gaal@streeling.edu",
  phone: "555-555-5555",
  message: "We fire engines on a test stand.",
};

// Answers the form with the given response and records alerts and PostHog events, then
// renders it.
const setup = (
  respond: (url: string, init: RequestInit) => Promise<Response> = async () =>
    new Response("{}", { status: 200 }),
) => {
  const fetch = vi.fn(respond);
  const alert = vi.fn();
  const capture = vi.fn();
  vi.stubGlobal("fetch", fetch);
  vi.stubGlobal("alert", alert);
  vi.stubGlobal("posthog", { capture });
  render(<ContactForm />);
  return { fetch, alert, capture };
};

const fill = (values: Partial<typeof FIELDS> = FIELDS): void => {
  const inputs: Record<keyof typeof FIELDS, HTMLElement> = {
    name: screen.getByPlaceholderText("Gaal Dornik"),
    email: screen.getByPlaceholderText("gaal@streeling.edu"),
    phone: screen.getByPlaceholderText("555-555-5555"),
    message: document.querySelector("textarea")!,
  };
  for (const [key, value] of Object.entries(values))
    fireEvent.change(inputs[key as keyof typeof FIELDS], { target: { value } });
};

const submit = (): HTMLButtonElement => screen.getByText("Submit →").closest("button")!;

const disabled = (): boolean => submit().getAttribute("aria-disabled") === "true";

const send = async (): Promise<void> => {
  await act(async () => {
    fireEvent.click(submit());
  });
};

const container = (): Element => document.querySelector(".contact-form-container")!;

describe("ContactForm", () => {
  describe("validation", () => {
    it("should flag every empty field and send nothing", async () => {
      const { fetch } = setup();
      await send();
      for (const message of [
        "Please enter your name",
        "Please enter a valid email",
        "Please enter a phone number",
        "Please enter a message",
      ])
        expect(screen.getByText(message)).toBeTruthy();
      expect(fetch).not.toHaveBeenCalled();
    });

    it("should reject an email without a domain", async () => {
      const { fetch } = setup();
      fill({ ...FIELDS, email: "gaal" });
      await send();
      expect(screen.getByText("Please enter a valid email")).toBeTruthy();
      expect(fetch).not.toHaveBeenCalled();
    });

    it("should reject a message over 50,000 characters", async () => {
      const { fetch } = setup();
      fill({ ...FIELDS, message: "a".repeat(50001) });
      await send();
      expect(screen.getByText("Message is too long")).toBeTruthy();
      expect(fetch).not.toHaveBeenCalled();
    });
  });

  describe("submission", () => {
    it("should post each field to Formspree", async () => {
      const { fetch } = setup();
      fill();
      await send();
      expect(fetch).toHaveBeenCalledOnce();
      const [url, init] = fetch.mock.calls[0];
      expect(url).toBe(ENDPOINT);
      expect(init.method).toBe("POST");
      expect(init.headers).toEqual({ Accept: "application/json" });
      expect(Object.fromEntries(init.body as FormData)).toEqual(FIELDS);
    });

    it("should disable the button while the request is in flight", async () => {
      const { promise, resolve } = Promise.withResolvers<Response>();
      setup(() => promise);
      fill();
      await send();
      expect(disabled()).toBe(true);
      await act(async () => resolve(new Response("{}", { status: 500 })));
      expect(disabled()).toBe(false);
    });

    it("should send the form once when clicked again in flight", async () => {
      const { fetch } = setup(() => new Promise(() => {}));
      fill();
      await send();
      await send();
      expect(fetch).toHaveBeenCalledOnce();
    });

    it("should keep the page when clicked again in flight", async () => {
      setup(() => new Promise(() => {}));
      fill();
      await send();
      let submitted: Event | undefined;
      document.querySelector("form")!.addEventListener("submit", (e) => {
        submitted = e;
      });
      await send();
      expect(submitted?.defaultPrevented).toBe(true);
    });

    it("should thank the visitor after a success", async () => {
      setup();
      fill();
      await send();
      expect(disabled()).toBe(true);
      expect(container().classList).toContain("success");
    });

    it("should capture the submission in PostHog after a success", async () => {
      const { capture } = setup();
      fill();
      await send();
      expect(capture).toHaveBeenCalledExactlyOnceWith(
        "contact_form_submitted",
        undefined,
        { transport: "sendBeacon" },
      );
    });

    it("should return to the form on back", async () => {
      setup();
      fill();
      await send();
      fireEvent.click(screen.getByText("Back"));
      expect(container().classList).not.toContain("success");
      expect(disabled()).toBe(false);
    });
  });

  describe("failure", () => {
    it("should alert and allow a retry when Formspree refuses the form", async () => {
      const { alert, capture } = setup(async () => new Response("{}", { status: 422 }));
      fill();
      await send();
      expect(alert).toHaveBeenCalledExactlyOnceWith(FAILURE);
      expect(capture).not.toHaveBeenCalled();
      expect(disabled()).toBe(false);
      expect(container().classList).not.toContain("success");
    });

    it("should alert and allow a retry when the request fails", async () => {
      const { alert } = setup(async () => {
        throw new TypeError("Failed to fetch");
      });
      fill();
      await send();
      expect(alert).toHaveBeenCalledExactlyOnceWith(FAILURE);
      expect(disabled()).toBe(false);
    });
  });
});
