// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type auth, connection, InvalidCredentialsError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { sideGaps } from "@synnaxlabs/lyra/styletest";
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
import { createSessionConsoleWrapper, renderWithStatus } from "@/testutil";

// A dead port: only the methods request is answered, by the stub below.
const CORE = createCore("alpha", { name: "Alpha", port: 9098 });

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
    if (["auto", "scroll"].includes(getComputedStyle(p).overflowY)) return p;
  throw new Error("no scrolling ancestor");
};

const buttonOf = (text: string): HTMLElement => {
  const button = screen.getByText(text).closest("button");
  assert(button != null);
  return button;
};

const expectInView = async (text: HTMLElement): Promise<void> => {
  const note = text.closest(".console-login__error");
  const form = text.closest(".console-login__form");
  assert(note != null && form != null);
  await vi.waitFor(() => {
    const { top, bottom } = note.getBoundingClientRect();
    const view = form.getBoundingClientRect();
    expect(top).toBeGreaterThanOrEqual(view.top - 1);
    expect(bottom).toBeLessThanOrEqual(view.bottom + 1);
  });
};

const cardHeight = (): number => {
  const card = document.querySelector(".console-shell__card");
  assert(card != null);
  return card.getBoundingClientRect().height;
};

const renderCores = async (cores = [CORE]) => {
  const { wrapper, store } = await createSessionConsoleWrapper({
    client: null,
    preloadedState: {
      [Session.Core.SLICE_NAME]: {
        ...Session.Core.ZERO_SLICE_STATE,
        cores: Object.fromEntries(cores.map((c) => [c.key, c])),
        order: cores.map(({ key }) => key),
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
  await screen.findByText(cores[0].name);
  return store;
};

const renderLogin = async () => {
  const store = await renderCores();
  fireEvent.click(screen.getByText(CORE.name));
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

  it.each([
    ["a tall window", 800],
    ["a window too short for the card", 600],
  ])("should keep the card's height from the Cores to the form in %s", async (_, h) => {
    const { innerWidth, innerHeight } = window;
    await page.viewport(1280, h);
    onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
    serveProviders([]);
    await renderCores();
    const height = cardHeight();
    expect(height).toBeLessThan(h);
    fireEvent.click(screen.getByText(CORE.name));
    await screen.findByText("I have an invite code");
    await vi.waitFor(() => expect(cardHeight()).toBeCloseTo(height, 0));
  });

  describe("with the reason a provider login failed", () => {
    const REASON = "Your account is not in the test stand group of this directory. ";

    const renderReturn = async (error: string, reason = REASON.repeat(3)) => {
      sessionStorage.setItem(
        "synnax-oidc-login",
        JSON.stringify({
          purpose: "login",
          core: CORE.key,
          provider: "idp-0",
          verifier: "verifier",
          state: "state",
          redirectUri: `${window.location.origin}/`,
        }),
      );
      const { href } = window.location;
      const query = new URLSearchParams({
        error,
        error_description: reason,
        state: "state",
      });
      window.history.replaceState(null, "", `?${query.toString()}`);
      onTestFinished(() => {
        sessionStorage.clear();
        window.history.replaceState(null, "", href);
      });
      await renderWithStatus(
        <Auth.Guard>
          <span>workspace</span>
        </Auth.Guard>,
        {
          client: null,
          status: connection.DEFAULT_STATUS,
          preloadedState: {
            [Session.Core.SLICE_NAME]: {
              ...Session.Core.ZERO_SLICE_STATE,
              // a Core with a password would open the workspace
              cores: { [CORE.key]: { ...CORE, password: "" } },
              order: [CORE.key],
              selected: CORE.key,
            },
          },
        },
      );
    };

    it.each([
      ["a warning", "access_denied", 1000],
      ["a warning", "access_denied", 600],
      ["an error", "server_error", 1000],
      ["an error", "server_error", 600],
    ])("should show all of %s for %s at height %i", async (_, error, height) => {
      const { innerWidth, innerHeight } = window;
      await page.viewport(1280, height);
      onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
      serveProviders(PROVIDERS.slice(0, 1));
      await renderReturn(error);
      await screen.findByText("Log in with idp-0");
      const note = screen.getByText(/not in the test stand group/);
      await expectInView(note);
    });

    it("should wrap a long word", async () => {
      serveProviders([]);
      await renderReturn("server_error", "a".repeat(300));
      const note = (await screen.findByText(/a{300}/)).closest(".console-login__error");
      assert(note != null);
      expect(note.scrollWidth).toBe(note.clientWidth);
    });
  });

  it.each([
    [1280, 800],
    [420, 700],
  ])("should show the error of an invite at %i by %i", async (width, height) => {
    const { innerWidth, innerHeight } = window;
    await page.viewport(width, height);
    onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
    serveProviders(PROVIDERS.slice(0, 2));
    await renderWithStatus(
      <Auth.ConnectionGuard>
        <span>workspace</span>
      </Auth.ConnectionGuard>,
      {
        client: createTestClient(),
        status: {
          ...connection.DEFAULT_STATUS,
          variant: "error",
          details: {
            ...connection.DEFAULT_STATUS.details,
            reason: "auth",
            error: new InvalidCredentialsError("invalid credentials"),
          },
        },
        preloadedState: {
          [Session.Core.SLICE_NAME]: {
            ...Session.Core.ZERO_SLICE_STATE,
            cores: { [CORE.key]: CORE },
            order: [CORE.key],
            selected: CORE.key,
          },
          [Session.Link.SLICE_NAME]: {
            ...Session.Link.ZERO_SLICE_STATE,
            invite: { core: CORE.key, code: `syi_${"k7Qm2xV9".repeat(8)}` },
          },
        },
      },
    );
    await screen.findByText("Log in with idp-1");
    await expectInView(screen.getByText("Incorrect username or password."));
  });

  it("should scroll a list of more Cores than the card holds", async () => {
    const cores = Array.from({ length: 20 }, (_, i) =>
      createCore(`core-${i}`, { name: `Core ${i}`, port: CORE.port }),
    );
    await renderCores(cores);
    const last = screen.getByText("Core 19").closest(".lyra-list__item");
    assert(last instanceof HTMLElement);
    const list = scrollParent(last);
    expect(list.scrollHeight).toBeGreaterThan(list.clientHeight);
    const { left, right } = sideGaps(last, list);
    expect(right).toBe(left);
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
});
