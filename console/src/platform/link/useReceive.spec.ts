// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import type { UnlistenFn } from "@tauri-apps/api/event";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { Link } from "@/platform/link";

const FIRST = ["synnax://cluster/c1"];
const SECOND = ["synnax://cluster/c2"];

type Handle = (urls: string[]) => void | Promise<void>;

/** STALLED never finishes, like a link that waits on the user. */
const STALLED: Handle = async () => await new Promise<void>(() => {});

interface Harness {
  handle: Mock<Handle>;
  openURL: (urls: string[]) => void;
  /** reload mounts the hook again, as a reload does, holding the given link. */
  reload: (held: string[] | null) => Promise<void>;
}

const mount = async (
  handle: Harness["handle"],
  held: string[] | null,
): Promise<(urls: string[]) => void> => {
  let openURL: (urls: string[]) => void = () => {};
  const onOpenURL = vi.fn(async (h: typeof openURL): Promise<UnlistenFn> => {
    openURL = h;
    return () => {};
  });
  const deps = Link.createTauriDeps({
    getCurrent: async () => held,
    onOpenUrl: onOpenURL,
  });
  renderHook(() => Link.useReceive(handle, deps));
  await waitFor(() => expect(onOpenURL).toHaveBeenCalled());
  await act(async () => await scheduler.nextTask());
  return (urls) => openURL(urls);
};

const setup = async (held: string[] | null, impl?: Handle): Promise<Harness> => {
  const handle = vi.fn<Handle>(impl);
  let openURL = await mount(handle, held);
  return {
    handle,
    openURL: (urls) => openURL(urls),
    reload: async (next) => {
      openURL = await mount(handle, next);
    },
  };
};

describe("Link.useReceive", () => {
  beforeEach(() => sessionStorage.clear());

  it("should pass on the link the app holds on load", async () => {
    const h = await setup(FIRST);
    expect(h.handle.mock.calls).toEqual([[FIRST]]);
  });

  it("should not pass on the held link again after a reload", async () => {
    const h = await setup(FIRST);
    await waitFor(() => expect(sessionStorage.length).toBe(1));
    await h.reload(FIRST);
    expect(h.handle.mock.calls).toEqual([[FIRST]]);
  });

  it("should pass on a held link that arrived during a reload", async () => {
    const h = await setup(FIRST);
    await h.reload(SECOND);
    expect(h.handle.mock.calls).toEqual([[FIRST], [SECOND]]);
  });

  it("should pass on the held link again when a reload cut its handling short", async () => {
    const h = await setup(FIRST, STALLED);
    await h.reload(FIRST);
    expect(h.handle.mock.calls).toEqual([[FIRST], [FIRST]]);
  });

  it("should pass on every link opened while running, repeats included", async () => {
    const h = await setup(null);
    act(() => h.openURL(FIRST));
    act(() => h.openURL(FIRST));
    expect(h.handle.mock.calls).toEqual([[FIRST], [FIRST]]);
  });

  it("should not pass on a link opened while running again after a reload", async () => {
    const h = await setup(null);
    act(() => h.openURL(SECOND));
    await waitFor(() => expect(sessionStorage.length).toBe(1));
    await h.reload(SECOND);
    expect(h.handle.mock.calls).toEqual([[SECOND]]);
  });

  it("should pass on an opened link again when a reload cut its handling short", async () => {
    const h = await setup(null, STALLED);
    act(() => h.openURL(SECOND));
    await h.reload(SECOND);
    expect(h.handle.mock.calls).toEqual([[SECOND], [SECOND]]);
  });

  it("should keep no link text in session storage", async () => {
    const invite = ["synnax://invite?host=core#invite=syi_secret"];
    const h = await setup(invite);
    await waitFor(() => expect(sessionStorage.length).toBe(1));
    const stored = Object.values({ ...sessionStorage }).join();
    expect(stored).not.toContain("syi_secret");
    await h.reload(invite);
    expect(h.handle.mock.calls).toEqual([[invite]]);
  });

  describe("web", () => {
    const WEB = "https://core.example.com/console/?type=range&key=r1&tab=2";

    const mountWeb = async (href: string, impl?: Handle) => {
      const location = { href };
      const replaceState = vi.fn(
        (_: unknown, __: string, url?: string | URL | null) => {
          if (url == null) return;
          location.href = url.toString();
        },
      );
      const handle = vi.fn<Handle>(impl);
      const deps = Link.createWebDeps({ location, history: { replaceState } });
      renderHook(() => Link.useReceive(handle, deps));
      await act(async () => await scheduler.nextTask());
      return { handle, location };
    };

    it("should pass on the link in the page address", async () => {
      const { handle } = await mountWeb(WEB);
      expect(handle.mock.calls).toEqual([[[WEB]]]);
    });

    it("should remove the link from the address once handled", async () => {
      const { location } = await mountWeb(WEB);
      expect(location.href).toBe("https://core.example.com/console/?tab=2");
    });

    it("should keep the link in the address while handling waits", async () => {
      const { location } = await mountWeb(WEB, STALLED);
      expect(location.href).toBe(WEB);
    });

    it("should pass on nothing for an address with no link", async () => {
      const { handle } = await mountWeb("https://core.example.com/console/");
      expect(handle).not.toHaveBeenCalled();
    });

    it("should pass on a link that a provider login dropped from the address", async () => {
      await mountWeb(WEB, STALLED);
      const { handle } = await mountWeb("https://core.example.com/");
      expect(handle.mock.calls).toEqual([[[WEB]]]);
    });

    it("should pass on a new link in the address over a saved one", async () => {
      await mountWeb(WEB, STALLED);
      const next = "https://core.example.com/console/?type=schematic&key=s1";
      const { handle } = await mountWeb(next);
      expect(handle.mock.calls).toEqual([[[next]]]);
    });

    it("should not pass on a handled link again after its address changes", async () => {
      await mountWeb(WEB);
      const { handle } = await mountWeb("https://core.example.com/");
      expect(handle).not.toHaveBeenCalled();
    });
  });
});
