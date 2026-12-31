// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type auth,
  AuthError,
  connection,
  SessionEndedError,
} from "@synnaxlabs/client";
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

const ENDED = "Your session ended. Log in again.";
// as tall as the longest note the Console writes: why the CNSA 2.0 proxy did not start
const LONGEST_NOTE =
  "The Console's CNSA 2.0 proxy did not start. The CA file " +
  "/home/operator/.config/synnax/" +
  "certificates/internal/propulsion/test-stand-7/ca-bundle.pem, " +
  "which SYNNAX_CLIENT_CA_CERT names, does not exist. Restart the Console after you " +
  "fix it.";
// as long as a real code, which wraps to two lines in the field a link fills
const LINKED_CODE = `syi_${"k7Qm2xV9".repeat(8)}`;
const CARD_HEIGHT = 700;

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

const formOf = (el: HTMLElement): HTMLElement => {
  const form = el.closest<HTMLElement>(".console-login__form");
  assert(form != null);
  return form;
};

// A bar keeps its room while nothing scrolls, so this compares the heights.
const scrolls = (el: HTMLElement): boolean =>
  getComputedStyle(el).overflowY !== "hidden" && el.scrollHeight > el.clientHeight;

const cardHeight = (): number => {
  const card = document.querySelector(".console-shell__card");
  assert(card != null);
  return card.getBoundingClientRect().height;
};

const buttonOf = (text: string): HTMLElement => {
  const button = screen.getByText(text).closest("button");
  assert(button != null);
  return button;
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
    const form = scrollParent(list);
    // three whole buttons and the rest of the login fit the card with no scroll
    await vi.waitFor(() => expect(form.scrollHeight).toBe(form.clientHeight));
    const bottom = (el: HTMLElement): number => el.getBoundingClientRect().bottom;
    list.scrollTop = 0;
    expect(bottom(buttonOf("Log in with idp-2"))).toBeCloseTo(bottom(list), 0);
    list.scrollTop = list.scrollHeight;
    expect(bottom(last)).toBeCloseTo(bottom(list), 0);
  });

  it.each([1, 2, 3, 10])(
    "should line up the buttons of %i providers with the submit button",
    async (count) => {
      serveProviders(PROVIDERS.slice(0, count));
      await renderLogin();
      await screen.findByText(`Log in with idp-${count - 1}`);
      const submit = document.querySelector("button[type='submit']");
      assert(submit != null);
      const { left, right } = submit.getBoundingClientRect();
      for (let i = 0; i < count; i++) {
        const button = buttonOf(`Log in with idp-${i}`).getBoundingClientRect();
        expect(button.left).toBeCloseTo(left, 0);
        expect(button.right).toBeCloseTo(right, 0);
      }
    },
  );

  describe("with the note of an ended session", () => {
    const rejected = (error: Error): connection.Status => ({
      ...connection.DEFAULT_STATUS,
      variant: "error",
      details: { ...connection.DEFAULT_STATUS.details, reason: "auth", error },
    });

    const renderEnded = async (
      providers: auth.OIDCLogin[] = [],
      invite: Session.Link.Invite | null = null,
    ) => {
      serveProviders(providers);
      const { setStatus } = await renderWithStatus(
        <Auth.ConnectionGuard>
          <span>workspace</span>
        </Auth.ConnectionGuard>,
        {
          client: createTestClient(),
          status: rejected(new SessionEndedError("session ended")),
          preloadedState: {
            [Session.Core.SLICE_NAME]: {
              ...Session.Core.ZERO_SLICE_STATE,
              cores: { [CORE.key]: CORE },
              order: [CORE.key],
              selected: CORE.key,
            },
            [Session.Link.SLICE_NAME]: { ...Session.Link.ZERO_SLICE_STATE, invite },
          },
        },
      );
      const form = formOf(await screen.findByText(ENDED));
      const showNote = async (message: string): Promise<void> => {
        setStatus(rejected(new AuthError(message)));
        await screen.findByText(message);
      };
      return { form, showNote };
    };

    it("should give the card one height in every state", async () => {
      await page.viewport(1280, 800);
      const { showNote } = await renderEnded(PROVIDERS.slice(0, 2));
      await screen.findByText("Log in with idp-1");
      const heights = [cardHeight()];
      await showNote(LONGEST_NOTE);
      heights.push(cardHeight());
      fireEvent.click(buttonOf("I have an invite code"));
      await screen.findByText("Choose a username and password");
      heights.push(cardHeight());
      // the back button leaves the invite code, then the login
      const back = (): void => {
        const button = document.querySelector<HTMLElement>(".console-login__back");
        assert(button != null);
        fireEvent.click(button);
      };
      back();
      await screen.findByText("I have an invite code");
      back();
      // the login shows the Core's name too, so this waits for the list's own button
      await screen.findByText("Add a Core");
      heights.push(cardHeight());
      expect(heights).toEqual(heights.map(() => CARD_HEIGHT));
    });

    it("should fit a linked invite, providers, and the longest note", async () => {
      await page.viewport(1280, 800);
      const { form, showNote } = await renderEnded(PROVIDERS, {
        core: CORE.key,
        code: LINKED_CODE,
      });
      await screen.findByText("Log in with idp-1");
      await showNote(LONGEST_NOTE);
      const note = screen.getByText(LONGEST_NOTE);
      const lines = note.clientHeight / parseFloat(getComputedStyle(note).lineHeight);
      expect(lines).toBeCloseTo(5, 1);
      expect(scrolls(form)).toBe(false);
    });

    it("should scroll the form of a window too short for the card", async () => {
      await page.viewport(1280, 480);
      const { form } = await renderEnded();
      expect(scrolls(form)).toBe(true);
      expect(cardHeight()).toBeLessThan(window.innerHeight);
    });
  });
});
