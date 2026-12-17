// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type auth, connection, SessionEndedError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, render, screen } from "@testing-library/react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

// A serving Core skips the Core step, and detection reports one for every browser
// build. The module is the only seam.
vi.mock("@/platform/core/detectConnection", () => ({
  detectConnection: () => null,
}));

import { Auth } from "@/feature/auth";
import { Session } from "@/session";
import { createCore } from "@/session/core/testutil";
import { createSessionConsoleWrapper, createStatusConsoleWrapper } from "@/testutil";

// A dead port: only the methods request is answered, by the stub below.
const CORE = createCore("alpha", { name: "Alpha", port: 9098 });

const ENDED = "Your session ended. Log in again.";

const PROVIDERS: auth.OIDCLogin[] = Array.from({ length: 10 }, (_, i) => ({
  provider: `idp-${i}`,
  issuer: `https://idp-${i}.example.com`,
  authorizationEndpoint: `https://idp-${i}.example.com/authorize`,
  clientId: "synnax",
}));

const serveProviders = (providers = PROVIDERS): void => {
  const real = globalThis.fetch;
  const spy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    if (!url.endsWith("/auth/methods")) return await real(input, init);
    const body = JSON.stringify({
      methods: ["password", "oidc"],
      providers,
    });
    return new Response(body, { headers: { "Content-Type": "application/json" } });
  });
  onTestFinished(() => spy.mockRestore());
};

const scrollParent = (el: HTMLElement): HTMLElement => {
  for (let p = el.parentElement; p != null; p = p.parentElement)
    if (getComputedStyle(p).overflowY === "auto") return p;
  throw new Error("no scrolling ancestor");
};

const buttonOf = (text: string): HTMLElement => {
  const button = screen.getByText(text).closest("button");
  assert(button != null);
  return button;
};

const renderLogin = async () => {
  const { wrapper, store } = await createSessionConsoleWrapper({
    client: null,
    preloadedState: {
      [Session.Core.SLICE_NAME]: {
        ...Session.Core.ZERO_SLICE_STATE,
        cores: { [CORE.key]: CORE },
        order: [CORE.key],
        selected: undefined,
      },
    },
  });
  render(
    <Auth.Guard>
      <span>workspace</span>
    </Auth.Guard>,
    { wrapper },
  );
  fireEvent.click(await screen.findByText(CORE.name));
  return store;
};

describe("auth/Login", () => {
  it("should log in when the user presses Enter in the password field", async () => {
    serveProviders([]);
    const store = await renderLogin();
    await screen.findByDisplayValue(CORE.username);
    const password = document.querySelector("input[type='password']");
    assert(password instanceof HTMLInputElement);
    await userEvent.type(password, "pass{Enter}");
    await vi.waitFor(() =>
      expect(store.getState().core.cores[CORE.key].lastLogin).toBeDefined(),
    );
    expect(store.getState().core.selected).toBe(CORE.key);
  });

  it("should scroll many providers in a window of three whole buttons", async () => {
    serveProviders();
    await renderLogin();
    await screen.findByText("Log in with idp-9");
    const last = buttonOf("Log in with idp-9");
    const list = scrollParent(last);
    const card = scrollParent(list);
    // the card grows to fit the form and the window, over a short transition
    await vi.waitFor(() => expect(card.scrollHeight).toBe(card.clientHeight));
    const bottom = (el: HTMLElement): number => el.getBoundingClientRect().bottom;
    list.scrollTop = 0;
    expect(bottom(buttonOf("Log in with idp-2"))).toBeCloseTo(bottom(list), 0);
    list.scrollTop = list.scrollHeight;
    expect(bottom(last)).toBeCloseTo(bottom(list), 0);
  });

  describe("with the note of an ended session", () => {
    const renderEnded = async (providers: auth.OIDCLogin[] = []) => {
      serveProviders(providers);
      const { wrapper } = await createStatusConsoleWrapper({
        client: createTestClient(),
        status: {
          ...connection.DEFAULT_STATUS,
          variant: "error",
          details: {
            ...connection.DEFAULT_STATUS.details,
            reason: "auth",
            error: new SessionEndedError("session ended"),
          },
        },
        preloadedState: {
          [Session.Core.SLICE_NAME]: {
            ...Session.Core.ZERO_SLICE_STATE,
            cores: { [CORE.key]: CORE },
            order: [CORE.key],
            selected: CORE.key,
          },
        },
      });
      render(
        <Auth.ConnectionGuard>
          <span>workspace</span>
        </Auth.ConnectionGuard>,
        { wrapper },
      );
      const note = await screen.findByText(ENDED);
      const form = scrollParent(note);
      // the card changes size over a short transition
      const settled = async (): Promise<void> => {
        let last = -1;
        await vi.waitFor(() => {
          const height = form.getBoundingClientRect().height;
          const changed = height !== last;
          last = height;
          if (changed) throw new Error("the card is still changing size");
        });
      };
      await settled();
      return { form, settled };
    };

    const fits = (form: HTMLElement): void =>
      expect(form.scrollHeight).toBe(form.clientHeight);

    it("should fit the card to the form in a normal window", async () => {
      await page.viewport(1280, 800);
      const { form } = await renderEnded();
      fits(form);
    });

    it("should fit the card to the providers and the invite code", async () => {
      await page.viewport(1280, 800);
      const { form, settled } = await renderEnded(PROVIDERS.slice(0, 2));
      await screen.findByText("Log in with idp-1");
      await settled();
      fits(form);
      fireEvent.click(buttonOf("I have an invite code"));
      await screen.findByText("Choose a username and password");
      await settled();
      fits(form);
    });

    it("should scroll the form of a window too short for it", async () => {
      await page.viewport(1280, 480);
      const { form } = await renderEnded();
      expect(form.scrollHeight).toBeGreaterThan(form.clientHeight);
      // the card is the form's parent
      const card = form.parentElement;
      assert(card != null);
      expect(card.getBoundingClientRect().height).toBeLessThan(window.innerHeight);
    });
  });
});
