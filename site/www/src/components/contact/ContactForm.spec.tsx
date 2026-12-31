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
const FAILURE = "Your message did not send. Try again, or email info@synnaxlabs.com.";

const FIELDS = {
  name: "Gaal Dornik",
  email: "gaal@streeling.edu",
  phone: "555-555-5555",
  message: "We fire engines on a test stand.",
};

// Answers the form with the given response and records PostHog events, then renders it.
const setup = (
  respond: (url: string, init: RequestInit) => Promise<Response> = async () =>
    new Response("{}", { status: 200 }),
) => {
  const fetch = vi.fn(respond);
  const capture = vi.fn();
  vi.stubGlobal("fetch", fetch);
  vi.stubGlobal("posthog", { capture });
  render(<ContactForm />);
  return { fetch, capture };
};

const fill = (values: Partial<typeof FIELDS> = FIELDS): void => {
  const inputs: Record<keyof typeof FIELDS, HTMLElement> = {
    name: screen.getByLabelText("Name"),
    email: screen.getByLabelText("Email"),
    phone: screen.getByLabelText("Phone"),
    message: screen.getByLabelText("What are you building, and how can we help?"),
  };
  for (const [key, value] of Object.entries(values))
    fireEvent.change(inputs[key as keyof typeof FIELDS], { target: { value } });
};

const submit = (): HTMLButtonElement =>
  screen.getByText("Send message").closest("button")!;

const disabled = (): boolean => submit().getAttribute("aria-disabled") === "true";

const send = async (): Promise<void> => {
  await act(async () => {
    fireEvent.click(submit());
  });
};

const container = (): Element => document.querySelector(".contact-form-container")!;

describe("ContactForm", () => {
  describe("validation", () => {
    it("should flag every empty required field and send nothing", async () => {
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

    it("should focus the first field with an error", async () => {
      setup();
      fill({ name: FIELDS.name, phone: FIELDS.phone });
      await send();
      expect(document.activeElement).toBe(screen.getByLabelText("Email"));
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
      const onSubmit = vi.fn();
      document.querySelector("form")!.addEventListener("submit", onSubmit);
      let clicked = true;
      await act(async () => {
        clicked = fireEvent.click(submit());
      });
      expect(clicked).toBe(false);
      expect(onSubmit).not.toHaveBeenCalled();
    });

    it("should thank the visitor after a success", async () => {
      setup();
      fill();
      await send();
      expect(disabled()).toBe(true);
      expect(container().classList).toContain("success");
    });

    it("should focus the thanks after a success", async () => {
      setup();
      fill();
      await send();
      expect(document.activeElement?.textContent).toBe("Thanks for reaching out!");
    });

    it("should let only the half in view take focus", async () => {
      setup();
      const form = document.querySelector("form")!;
      const thanks = document.querySelector(".contact-success-message")!;
      const inert = () => [form, thanks].map((el) => el.hasAttribute("inert"));
      expect(inert()).toEqual([false, true]);
      fill();
      await send();
      expect(inert()).toEqual([true, false]);
      fireEvent.click(screen.getByText("Back"));
      expect(inert()).toEqual([false, true]);
      expect(document.activeElement).toBe(submit());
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
    it("should clear the message when the retry succeeds", async () => {
      const responses = [500, 200];
      setup(async () => new Response("{}", { status: responses.shift() }));
      fill();
      await send();
      expect(screen.getByRole("alert").textContent).toBe(FAILURE);
      await send();
      expect(screen.getByRole("alert").textContent).toBe("");
      expect(container().classList).toContain("success");
    });

    it("should say so and allow a retry when Formspree refuses the form", async () => {
      const { capture } = setup(async () => new Response("{}", { status: 422 }));
      fill();
      await send();
      expect(screen.getByRole("alert").textContent).toBe(FAILURE);
      expect(capture).not.toHaveBeenCalled();
      expect(disabled()).toBe(false);
      expect(container().classList).not.toContain("success");
    });

    it("should say so and allow a retry when the request fails", async () => {
      setup(async () => {
        throw new TypeError("Failed to fetch");
      });
      fill();
      await send();
      expect(screen.getByRole("alert").textContent).toBe(FAILURE);
      expect(disabled()).toBe(false);
    });
  });
});
