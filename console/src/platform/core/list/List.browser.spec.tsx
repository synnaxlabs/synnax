// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Core } from "@/platform/core";
import { fillConnectForm, renderCoreUI } from "@/platform/core/testutil";
import { Link } from "@/platform/link";
import { findButton } from "@/platform/modals/testutil";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import {
  CaptureStatuses,
  disableActEnvironment,
  dragOnto,
  getBySelector,
  HaulProvider,
} from "@/testutil";

const ALPHA = createCore("Alpha", { clusterKey: "cluster-alpha" });
const BRAVO = createCore("Bravo", { port: 9099, clusterKey: undefined });

const names = (container: HTMLElement): string[] =>
  Array.from(
    container.querySelectorAll<HTMLElement>(".console-core-list-item__name"),
    (el) => el.textContent,
  );

const renderWithStatuses = async (
  ...args: Parameters<typeof renderCoreUI>
): Promise<() => Status.NotificationSpec[]> => {
  let statuses: Status.NotificationSpec[] = [];
  await renderCoreUI(
    <>
      {args[0]}
      <CaptureStatuses onStatuses={(next) => (statuses = next)} />
    </>,
    args[1],
  );
  return () => statuses;
};

describe("Core List", () => {
  it("should call onChange with the clicked Core's key", async () => {
    const onChange = vi.fn();
    await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={onChange} />,
      createCoreState([ALPHA, BRAVO], ALPHA.key),
    );
    fireEvent.click(await screen.findByText("Bravo"));
    await waitFor(() => expect(onChange).toHaveBeenCalled());
    expect(onChange.mock.lastCall?.[0]).toBe(BRAVO.key);
  });

  it("should open the connect modal from the empty action", async () => {
    const { container } = await renderCoreUI(
      <Core.List value={undefined} onChange={vi.fn()} />,
      createCoreState([]),
    );
    // The footer create button carries the same label, so scope to the list body.
    const items = getBySelector<HTMLElement>(container, ".console-core-list__items");
    fireEvent.click(await within(items).findByText("Add Core"));
    await waitFor(() =>
      expect(screen.getByPlaceholderText("Synnax Core")).toBeTruthy(),
    );
  });

  it("should open the connect modal in edit mode from the context menu", async () => {
    await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Edit"));
    await waitFor(() => {
      const nameInput = screen.getByPlaceholderText<HTMLInputElement>("Synnax Core");
      expect(nameInput.value).toEqual("Alpha");
    });
  });

  it("should offer Reload Console from a Core's context menu", async () => {
    await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  // The link names the cluster, not the record, so it opens on a machine whose own
  // record for that cluster carries a different key.
  it("should copy a link to the Core's cluster from the context menu", async () => {
    const writeText = stubClipboardWriteText();
    await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Copy link"));
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    expect(writeText.mock.calls[0][0]).toBe(
      Link.createWeb(window.location.href, "cluster-alpha"),
    );
  });

  it("should copy no link and report it for a Core that has never connected", async () => {
    const writeText = stubClipboardWriteText();
    const statuses = await renderWithStatuses(
      <Core.List value={BRAVO.key} onChange={vi.fn()} />,
      createCoreState([BRAVO], BRAVO.key),
    );
    fireEvent.contextMenu(await screen.findByText("Bravo"));
    fireEvent.click(await screen.findByText("Copy link"));
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: "Bravo",
          message: "Failed to copy link",
        }),
      ),
    );
    expect(writeText).not.toHaveBeenCalled();
  });

  it("should copy a Core's address from the context menu", async () => {
    const writeText = stubClipboardWriteText();
    await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA, BRAVO], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Bravo"));
    fireEvent.click(await screen.findByText("Copy address"));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith("localhost:9099"));
  });

  it("should remove a Core and reselect a sibling from the context menu", async () => {
    const onChange = vi.fn();
    const { store } = await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={onChange} />,
      createCoreState([ALPHA, BRAVO], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Remove"));
    expect(onChange).toHaveBeenCalledWith(BRAVO.key);
    expect(Session.Core.selectState(store.getState(), ALPHA.key)).toBeUndefined();
    expect(Session.Core.selectState(store.getState(), BRAVO.key)).toBeDefined();
  });

  it("should list a Core added through the connect modal", async () => {
    await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA], ALPHA.key),
    );
    fireEvent.click(await screen.findByText("Add a Core"));
    await screen.findByPlaceholderText("Synnax Core");
    fillConnectForm("Charlie", "localhost", "9097");
    fireEvent.click(findButton("Connect"));
    expect(await screen.findByText("Charlie")).toBeTruthy();
    await waitFor(() =>
      expect(screen.queryByPlaceholderText("Synnax Core")).toBeNull(),
    );
  });

  it("should leave the Core's key alone when refreshing the connection", async () => {
    const { store } = await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Refresh connection"));
    await waitFor(() => expect(screen.queryByText("Refresh connection")).toBeNull());
    // The address is the key, so a connection tells the session nothing new about it.
    const cores = Object.values(store.getState()[Session.Core.SLICE_NAME].cores);
    expect(cores).toHaveLength(1);
    expect(cores[0].key).toBe(ALPHA.key);
  });

  it("should rename a Core to a new name from the context menu", async () => {
    const { store } = await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Rename"));
    const editable = screen.getByText("Alpha");
    await waitFor(() => expect(editable.getAttribute("contenteditable")).toBe("true"));
    editable.innerText = "Beta";
    fireEvent.keyDown(editable, { key: "Enter" });
    await waitFor(() =>
      expect(Session.Core.selectState(store.getState(), ALPHA.key)?.name).toBe("Beta"),
    );
  });

  it("should show Cores in the order the user added them", async () => {
    const { container } = await renderCoreUI(
      <Core.List value={undefined} onChange={vi.fn()} />,
      createCoreState([BRAVO, ALPHA]),
    );
    await screen.findByText("Alpha");
    expect(names(container)).toEqual(["Bravo", "Alpha"]);
  });

  it("should keep a renamed Core in its place", async () => {
    const { container } = await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA, BRAVO], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Rename"));
    const editable = screen.getByText("Alpha");
    await waitFor(() => expect(editable.getAttribute("contenteditable")).toBe("true"));
    editable.innerText = "Zulu";
    fireEvent.keyDown(editable, { key: "Enter" });
    await waitFor(() => expect(names(container)).toEqual(["Zulu", "Bravo"]));
  });

  it("should move a dragged Core to the place of the one it drops on", async () => {
    const CHARLIE = createCore("Charlie");
    const { container, store } = await renderCoreUI(
      <HaulProvider>
        <Core.List value={undefined} onChange={vi.fn()} />
      </HaulProvider>,
      createCoreState([ALPHA, BRAVO, CHARLIE]),
    );
    dragOnto(await screen.findByText("Alpha"), await screen.findByText("Charlie"));
    await waitFor(() =>
      expect(names(container)).toEqual(["Bravo", "Charlie", "Alpha"]),
    );
    expect(store.getState()[Session.Core.SLICE_NAME].order).toEqual([
      BRAVO.key,
      CHARLIE.key,
      ALPHA.key,
    ]);
  });

  it("should show the user of each Core at one address", async () => {
    const pat = createCore("Core", { user: "Pat" });
    const sam = createCore("Core A", { user: "Sam" });
    const fresh = createCore("Core B");
    await renderCoreUI(
      <Core.List value={undefined} onChange={vi.fn()} />,
      createCoreState([pat, sam, fresh]),
    );
    const address = `${pat.host}:${pat.port}`;
    expect(await screen.findByText(`${address} · Pat`)).toBeTruthy();
    expect(screen.getByText(`${address} · Sam`)).toBeTruthy();
    expect(screen.getByText(address)).toBeTruthy();
  });

  // A name is a label, not an identity, so two Cores may share one.
  it("should accept renaming a Core to a name another Core already has", async () => {
    const { store } = await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA, BRAVO], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Rename"));
    const editable = screen.getByText("Alpha");
    await waitFor(() => expect(editable.getAttribute("contenteditable")).toBe("true"));
    editable.innerText = "Bravo";
    fireEvent.keyDown(editable, { key: "Enter" });
    await waitFor(() =>
      expect(Session.Core.selectState(store.getState(), ALPHA.key)?.name).toBe("Bravo"),
    );
    expect(Session.Core.selectState(store.getState(), BRAVO.key)?.name).toBe("Bravo");
  });

  it("should accept renaming a Core to the name it already has", async () => {
    const { store } = await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA, BRAVO], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Rename"));
    const editable = screen.getByText("Alpha");
    await waitFor(() => expect(editable.getAttribute("contenteditable")).toBe("true"));
    editable.innerText = "Alpha ";
    fireEvent.keyDown(editable, { key: "Enter" });
    await waitFor(() => expect(editable.getAttribute("contenteditable")).toBe("false"));
    expect(Session.Core.selectState(store.getState(), ALPHA.key)?.name).toBe("Alpha");
  });

  it("should open the connect modal from the header add button", async () => {
    await renderCoreUI(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA], ALPHA.key),
    );
    const addButton = screen
      .getAllByRole("button")
      .find((b) => b.querySelector("svg.lyra-icon--add"));
    if (addButton == null) throw new Error("add button not found");
    fireEvent.click(addButton);
    await waitFor(() => {
      const nameInput = screen.getByPlaceholderText<HTMLInputElement>("Synnax Core");
      expect(nameInput.value).toEqual("");
    });
  });

  it("should show why a Core is unreachable in its status tooltip", async () => {
    await renderCoreUI(
      <Core.List value={BRAVO.key} onChange={vi.fn()} />,
      createCoreState([BRAVO], BRAVO.key),
    );
    fireEvent.pointerOver(await screen.findByText("Unreachable"), {
      pointerType: "mouse",
    });
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText("Cannot reach Core")).toBeTruthy();
    expect(
      within(tooltip).getByText(`Cannot reach Core at ${BRAVO.host}:${BRAVO.port}`),
    ).toBeTruthy();
  });
});

describe("Core List against a live Core", () => {
  disableActEnvironment();

  it("should report a refreshed connection to a reachable Core", async () => {
    const statuses = await renderWithStatuses(
      <Core.List value={ALPHA.key} onChange={vi.fn()} />,
      createCoreState([ALPHA], ALPHA.key),
    );
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Refresh connection"));
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          variant: "success",
          name: "Alpha",
          message: "Connected to Core",
        }),
      ),
    );
  });
});
