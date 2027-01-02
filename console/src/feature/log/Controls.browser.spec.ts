// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, log } from "@synnaxlabs/client";
import { RoleClients } from "@synnaxlabs/client/testutil";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { aether } from "@synnaxlabs/pluto/ether";
import { id } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement, type ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import * as z from "zod";

import { Log } from "@/feature/log";
import { client, renderLog } from "@/feature/log/toolbar/testutil";
import { inPointer, POINTER_REGISTRY } from "@/platform/vis/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";

const roles = new RoleClients(client);

const stateZ = z.looseObject({});

// The real worker needs a canvas. The log renders its controls without one.
class WorkerStub extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "log";
  override schema = stateZ;
}

const REGISTRY = { [WorkerStub.TYPE]: WorkerStub, ...POINTER_REGISTRY };

// This worker reports whether lines arrived unseen.
const createWorker = (unseen: boolean): aether.ComponentRegistry => {
  class Worker extends aether.Leaf<typeof stateZ> {
    static readonly TYPE = "log";
    override schema = stateZ;

    override afterUpdate(): void {
      if (this.state.empty === false && this.state.unseen === unseen) return;
      this.setState((s) => ({ ...s, empty: false, unseen }));
    }
  }
  return { [Worker.TYPE]: Worker, ...POINTER_REGISTRY };
};

const { Content } = Log.TABS[log.TYPE_RESOURCE_ID.type];

await Content.preload();

const ContentInPointer = inPointer(Content);

const renderControls = async (unseen: boolean) => {
  const ch = await client.channels.create({
    name: id.create(),
    dataType: DataType.STRING,
    virtual: true,
  });
  return await renderLog(ContentInPointer, {
    additionalRegistry: createWorker(unseen),
    log: {
      channels: [log.channelEntryZ.parse({ channel: ch.key })],
    },
  });
};

const DOT = "New lines";

describe("log/Controls", () => {
  it("should show a dot when lines arrive while the log is paused", async () => {
    const { key, store } = await renderControls(true);
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    expect(await screen.findByLabelText(DOT)).toBeDefined();
  });

  it("should show no dot when no lines arrived", async () => {
    const { key, store } = await renderControls(false);
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    await screen.findByLabelText("Pause scrolling");
    await act(async () => {});
    expect(screen.queryByLabelText(DOT)).toBeNull();
  });

  it("should clear the dot when the log resumes", async () => {
    const { key, store } = await renderControls(true);
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    await screen.findByLabelText(DOT);
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: false }));
    });
    expect(screen.queryByLabelText(DOT)).toBeNull();
  });

  it("should keep the button the same width when paused with the dot", async () => {
    const { key, store } = await renderControls(true);
    const rect = (): DOMRect =>
      screen.getByLabelText("Pause scrolling").getBoundingClientRect();
    await screen.findByLabelText("Pause scrolling");
    const playing = rect();
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    await screen.findByLabelText(DOT);
    const paused = rect();
    expect(paused.width).toBe(playing.width);
    expect(paused.height).toBe(playing.height);
  });
});

type Store = Awaited<ReturnType<typeof renderLog>>["store"];

const searchIn = (store: Store, key: string): Session.Log.SearchState | undefined =>
  documentIn(store.getState()[Session.Log.SLICE_NAME], key)?.search;

const searchToggle = async (): Promise<HTMLElement> =>
  await screen.findByRole("button", { name: "Search" });

const openSearch = async (text: string): Promise<void> => {
  fireEvent.click(await searchToggle());
  fireEvent.change(screen.getByLabelText("Search text"), { target: { value: text } });
};

describe("log/Controls search", () => {
  it("should store the search text, mode, and filter", async () => {
    const { key, store } = await renderLog(ContentInPointer, {
      additionalRegistry: REGISTRY,
    });
    await openSearch("err");
    fireEvent.click(screen.getByRole("button", { name: "Use regex" }));
    fireEvent.click(screen.getByRole("button", { name: "Show only matching lines" }));
    await waitFor(() =>
      expect(searchIn(store, key)).toEqual({
        text: "err",
        mode: "regex",
        filtered: true,
      }),
    );
  });

  it("should show an error only for an invalid regex", async () => {
    await renderLog(ContentInPointer, { additionalRegistry: REGISTRY });
    await openSearch("(");
    expect(screen.queryByText("Invalid regex")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Use regex" }));
    expect(await screen.findByText("Invalid regex")).toBeDefined();
  });

  it("should keep the row 1 buttons in place when the search opens", async () => {
    await renderLog(ContentInPointer, { additionalRegistry: REGISTRY });
    const toggle = await searchToggle();
    const pause = screen.getByRole("button", { name: "Pause scrolling" });
    const before = [toggle.getBoundingClientRect(), pause.getBoundingClientRect()];
    await openSearch("err");
    expect([toggle.getBoundingClientRect(), pause.getBoundingClientRect()]).toEqual(
      before,
    );
  });

  it("should press the search toggle while the search is open", async () => {
    await renderLog(ContentInPointer, { additionalRegistry: REGISTRY });
    const toggle = await searchToggle();
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    await openSearch("err");
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
  });

  it("should end the search on a second press of the search toggle", async () => {
    const { key, store } = await renderLog(ContentInPointer, {
      additionalRegistry: REGISTRY,
    });
    await openSearch("err");
    fireEvent.click(await searchToggle());
    await waitFor(() => expect(searchIn(store, key)?.text).toBe(""));
    expect(screen.queryByLabelText("Search text")).toBeNull();
    expect((await searchToggle()).getAttribute("aria-pressed")).toBe("false");
  });

  it("should name the Cancel shortcut in the search toggle while open", async () => {
    await renderLog(ContentInPointer, { additionalRegistry: REGISTRY });
    await openSearch("err");
    const toggle = await searchToggle();
    await act(async () => await userEvent.hover(toggle));
    expect((await screen.findByRole("tooltip")).textContent).toMatch(/^Close search/);
  });

  it("should keep every tooltip off the search field and the buttons", async () => {
    await renderLog(ContentInPointer, { additionalRegistry: REGISTRY });
    await openSearch("err");
    const names = [
      "Search",
      "Pause scrolling",
      "Use regex",
      "Show only matching lines",
    ];
    const buttons = names.map((name) => screen.getByRole("button", { name }));
    const covered = [screen.getByLabelText("Search text"), ...buttons].map((el) =>
      el.getBoundingClientRect(),
    );
    const overlaps = (a: DOMRect, b: DOMRect): boolean =>
      a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;
    for (const button of buttons) {
      await act(async () => await userEvent.hover(button));
      const tip = (await screen.findByRole("tooltip")).getBoundingClientRect();
      expect(covered.filter((r) => overlaps(tip, r))).toEqual([]);
      await act(async () => await userEvent.unhover(button));
      await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
    }
  });

  it("should end the search on Escape", async () => {
    const { key, store } = await renderLog(ContentInPointer, {
      additionalRegistry: REGISTRY,
    });
    await openSearch("err");
    fireEvent.keyDown(screen.getByLabelText("Search text"), { key: "Escape" });
    await waitFor(() => expect(searchIn(store, key)?.text).toBe(""));
    expect(screen.queryByLabelText("Search text")).toBeNull();
  });

  it("should end the search on Escape from a search button", async () => {
    const { key, store } = await renderLog(ContentInPointer, {
      additionalRegistry: REGISTRY,
    });
    await openSearch("err");
    const regex = screen.getByRole("button", { name: "Use regex" });
    regex.focus();
    fireEvent.keyDown(regex, { key: "Escape", code: "Escape" });
    await waitFor(() => expect(searchIn(store, key)?.text).toBe(""));
    expect(screen.queryByLabelText("Search text")).toBeNull();
  });

  it("should keep Escape in the search box from the commands around it", async () => {
    await renderLog(ContentInPointer, { additionalRegistry: REGISTRY });
    await openSearch("err");
    const onKeyDown = vi.fn();
    document.addEventListener("keydown", onKeyDown);
    fireEvent.keyDown(screen.getByLabelText("Search text"), { key: "Escape" });
    document.removeEventListener("keydown", onKeyDown);
    expect(onKeyDown).not.toHaveBeenCalled();
  });

  it("should show a stored search without taking the focus", async () => {
    await renderLog(ContentInPointer, {
      additionalRegistry: REGISTRY,
      preloadedState: (key) => ({
        [Session.Log.SLICE_NAME]: {
          ...Session.Log.ZERO_SLICE_STATE,
          windows: {
            [MAIN_WINDOW]: {
              [key]: {
                ...Session.Log.ZERO_STATE,
                search: { ...Session.Log.ZERO_STATE.search, text: "err" },
              },
            },
          },
        },
      }),
    });
    const input = await screen.findByDisplayValue("err");
    expect(document.activeElement).not.toBe(input);
  });

  it("should focus the search text when the toggle opens the search", async () => {
    await renderLog(ContentInPointer, { additionalRegistry: REGISTRY });
    fireEvent.click(await searchToggle());
    expect(document.activeElement).toBe(screen.getByLabelText("Search text"));
  });

  it("should keep a copy in the search box from reaching the log", async () => {
    const onCopy = vi.fn();
    const InLog = (): ReactElement =>
      createElement("div", { onCopy }, createElement(ContentInPointer));
    await renderLog(InLog, { additionalRegistry: REGISTRY });
    await openSearch("err");
    fireEvent.copy(screen.getByLabelText("Search text"));
    expect(onCopy).not.toHaveBeenCalled();
  });

  it("should show how far back a filtered log searched in the toolbar", async () => {
    class Searched extends aether.Leaf<typeof stateZ> {
      static readonly TYPE = "log";
      override schema = stateZ;

      override afterUpdate(): void {
        if (this.state.searchedTo !== "") return;
        this.setState((s) => ({ ...s, empty: true, searchedTo: "86400000000000" }));
      }
    }
    await renderLog(ContentInPointer, {
      additionalRegistry: { [Searched.TYPE]: Searched, ...POINTER_REGISTRY },
    });
    await openSearch("err");
    const status = await screen.findByText(/^Searched back to /);
    expect(screen.getByRole("toolbar").contains(status)).toBe(true);
  });

  it("should let a viewer search", async () => {
    const { key, store } = await renderLog(ContentInPointer, {
      additionalRegistry: REGISTRY,
      as: await roles.get("Viewer"),
    });
    await openSearch("err");
    await waitFor(() => expect(searchIn(store, key)?.text).toBe("err"));
  });
});
