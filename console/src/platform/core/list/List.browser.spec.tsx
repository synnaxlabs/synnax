// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth } from "@synnaxlabs/client";
import {
  createTestClient,
  TEST_CREDENTIALS,
  testCoreAddress,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import type { Runtime } from "@/session/runtime";

const mocks = vi.hoisted(
  (): {
    engine: "web" | "tauri";
    tlsProxy?: string;
    tlsProxyError?: Runtime.TLSProxyError;
  } => ({
    engine: "tauri",
  }),
);

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Core } from "@/platform/core";
import {
  connectNameInput,
  fillConnectForm,
  renderCoreUI,
} from "@/platform/core/testutil";
import { Link } from "@/platform/link";
import { findButton } from "@/platform/modals/testutil";
import { Session } from "@/session";
import { createCore, createCoreState, keychainAccount } from "@/session/core/testutil";
import {
  captureFetchURLs,
  CaptureStatuses,
  disableActEnvironment,
  dragOnto,
  expectProxyReason,
  getBySelector,
  HaulProvider,
  TLS_PROXY,
  TLS_PROXY_ERROR,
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

// Renders the list over the Cores, with selected as the selected Core.
const renderList = async (
  cores: Session.Core.Core[],
  selected?: Session.Core.Core,
  onChange = vi.fn(),
) =>
  await renderCoreUI(
    <Core.List value={selected?.key} onChange={onChange} />,
    createCoreState(cores, selected?.key),
  );

// Renders the list as renderList does, and returns the statuses it reports.
const renderListWithStatuses = async (
  cores: Session.Core.Core[],
  selected?: Session.Core.Core,
) =>
  await renderWithStatuses(
    <Core.List value={selected?.key} onChange={vi.fn()} />,
    createCoreState(cores, selected?.key),
  );

// Renames the Core named from to the name to through its context menu.
const rename = async (from: string, to: string): Promise<HTMLElement> => {
  fireEvent.contextMenu(await screen.findByText(from));
  fireEvent.click(await screen.findByText("Rename"));
  const editable = screen.getByText(from);
  await waitFor(() => expect(editable.getAttribute("contenteditable")).toBe("true"));
  editable.innerText = to;
  fireEvent.keyDown(editable, { key: "Enter" });
  return editable;
};

// Answers each keychain read with read, and gives each deleted account.
const stubKeychain = (read: () => string | null = () => null): (() => unknown[]) => {
  const deleted: unknown[] = [];
  mockIPC((cmd, args) => {
    if (cmd === "keychain_delete") deleted.push(args);
    return cmd === "keychain_get" ? read() : undefined;
  });
  // Unmount first, so that a late effect does not call the cleared mock.
  onTestFinished(() => {
    cleanup();
    clearMocks();
  });
  return () => deleted;
};

describe("Core List", () => {
  it("should call onChange with the clicked Core's key", async () => {
    const onChange = vi.fn();
    await renderList([ALPHA, BRAVO], ALPHA, onChange);
    fireEvent.click(await screen.findByText("Bravo"));
    await waitFor(() => expect(onChange).toHaveBeenCalled());
    expect(onChange.mock.lastCall?.[0]).toBe(BRAVO.key);
  });

  it("should open the connect modal from the empty action", async () => {
    const { container } = await renderList([]);
    // The footer create button carries the same label, so scope to the list body.
    const items = getBySelector<HTMLElement>(container, ".console-core-list__items");
    fireEvent.click(await within(items).findByText("Add Core"));
    await waitFor(() => expect(connectNameInput()).toBeTruthy());
  });

  it("should open the connect modal in edit mode from the context menu", async () => {
    await renderList([ALPHA], ALPHA);
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Edit"));
    await waitFor(() => {
      const nameInput = connectNameInput();
      expect(nameInput.value).toEqual("Alpha");
    });
  });

  it("should offer Reload Console from a Core's context menu", async () => {
    await renderList([ALPHA], ALPHA);
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("should copy a link to the Core from the context menu", async () => {
    const writeText = stubClipboardWriteText();
    await renderList([ALPHA], ALPHA);
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Copy link"));
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    expect(writeText.mock.calls[0][0]).toBe(Link.create(ALPHA));
  });

  it("should copy a link to a Core that has never connected", async () => {
    const writeText = stubClipboardWriteText();
    await renderList([BRAVO], BRAVO);
    fireEvent.contextMenu(await screen.findByText("Bravo"));
    fireEvent.click(await screen.findByText("Copy link"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(`http://${BRAVO.host}:9099/`),
    );
  });

  it("should put the host of an IPv6 Core in brackets", async () => {
    const core = createCore("Local", { host: "::1", port: 9091 });
    await renderList([core], core);
    expect(await screen.findByText("[::1]:9091")).toBeTruthy();
  });

  it("should copy a Core's address from the context menu", async () => {
    const writeText = stubClipboardWriteText();
    await renderList([ALPHA, BRAVO], ALPHA);
    fireEvent.contextMenu(await screen.findByText("Bravo"));
    fireEvent.click(await screen.findByText("Copy address"));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith("localhost:9099"));
  });

  it("should remove a Core and reselect a sibling from the context menu", async () => {
    stubKeychain();
    const onChange = vi.fn();
    const { store } = await renderList([ALPHA, BRAVO], ALPHA, onChange);
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Remove"));
    await screen.findByText(/^This Console forgets the address of the Core/);
    expect(onChange).not.toHaveBeenCalled();
    fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
    await waitFor(() => expect(onChange).toHaveBeenCalledWith(BRAVO.key));
    expect(Session.Core.selectState(store.getState(), ALPHA.key)).toBeUndefined();
    expect(Session.Core.selectState(store.getState(), BRAVO.key)).toBeDefined();
  });

  it("should keep a Core when the user cancels its removal", async () => {
    const onChange = vi.fn();
    const { store } = await renderList([ALPHA, BRAVO], ALPHA, onChange);
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Remove"));
    await screen.findByText("Are you sure you want to remove Alpha?");
    fireEvent.click(findButton("Cancel"));
    await waitFor(() => expect(screen.queryByText(/^Are you sure/)).toBeNull());
    expect(onChange).not.toHaveBeenCalled();
    expect(Session.Core.selectState(store.getState(), ALPHA.key)).toBeDefined();
  });

  it("should list a Core added through the connect modal", async () => {
    await renderList([ALPHA], ALPHA);
    fireEvent.click(await screen.findByText("Add a Core"));
    await screen.findByLabelText(/^Name/);
    fillConnectForm("Charlie", "localhost", "9097");
    fireEvent.click(findButton("Connect"));
    expect(await screen.findByText("Charlie")).toBeTruthy();
    await waitFor(() => expect(screen.queryByLabelText(/^Name/)).toBeNull());
  });

  it("should leave the Core's key alone when refreshing the connection", async () => {
    const { store } = await renderList([ALPHA], ALPHA);
    fireEvent.contextMenu(await screen.findByText("Alpha"));
    fireEvent.click(await screen.findByText("Refresh connection"));
    await waitFor(() => expect(screen.queryByText("Refresh connection")).toBeNull());
    // The address is the key, so a connection tells the session nothing new about it.
    const cores = Object.values(store.getState()[Session.Core.SLICE_NAME].cores);
    expect(cores).toHaveLength(1);
    expect(cores[0].key).toBe(ALPHA.key);
  });

  it("should rename a Core to a new name from the context menu", async () => {
    const { store } = await renderList([ALPHA], ALPHA);
    await rename("Alpha", "Beta");
    await waitFor(() =>
      expect(Session.Core.selectState(store.getState(), ALPHA.key)?.name).toBe("Beta"),
    );
  });

  it("should show Cores in the order the user added them", async () => {
    const { container } = await renderList([BRAVO, ALPHA]);
    await screen.findByText("Alpha");
    expect(names(container)).toEqual(["Bravo", "Alpha"]);
  });

  it("should keep a renamed Core in its place", async () => {
    const { container } = await renderList([ALPHA, BRAVO], ALPHA);
    await rename("Alpha", "Zulu");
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
    await renderList([pat, sam, fresh]);
    const address = `${pat.host}:${pat.port}`;
    expect(await screen.findByText(`${address} · Pat`)).toBeTruthy();
    expect(screen.getByText(`${address} · Sam`)).toBeTruthy();
    expect(screen.getByText(address)).toBeTruthy();
  });

  // A name is a label, not an identity, so two Cores may share one.
  it("should accept renaming a Core to a name another Core already has", async () => {
    const { store } = await renderList([ALPHA, BRAVO], ALPHA);
    await rename("Alpha", "Bravo");
    await waitFor(() =>
      expect(Session.Core.selectState(store.getState(), ALPHA.key)?.name).toBe("Bravo"),
    );
    expect(Session.Core.selectState(store.getState(), BRAVO.key)?.name).toBe("Bravo");
  });

  it("should accept renaming a Core to the name it already has", async () => {
    const { store } = await renderList([ALPHA, BRAVO], ALPHA);
    const editable = await rename("Alpha", "Alpha ");
    await waitFor(() => expect(editable.getAttribute("contenteditable")).toBe("false"));
    expect(Session.Core.selectState(store.getState(), ALPHA.key)?.name).toBe("Alpha");
  });

  it("should open the connect modal from the header add button", async () => {
    await renderList([ALPHA], ALPHA);
    const addButton = screen
      .getAllByRole("button")
      .find((b) => b.querySelector("svg.lyra-icon--add"));
    if (addButton == null) throw new Error("add button not found");
    fireEvent.click(addButton);
    await waitFor(() => {
      const nameInput = connectNameInput();
      expect(nameInput.value).toEqual("");
    });
  });

  it("should show why a Core is unreachable in its status tooltip", async () => {
    await renderList([BRAVO], BRAVO);
    fireEvent.pointerOver(await screen.findByText("Unreachable"), {
      pointerType: "mouse",
    });
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText("Cannot reach Core")).toBeTruthy();
    expect(
      within(tooltip).getByText(
        `Cannot reach Core at ${BRAVO.host}:${BRAVO.port}. The server may be down, ` +
          "or it may use TLS.",
      ),
    ).toBeTruthy();
  });
});

describe("Core List with a CNSA 2.0 Core", () => {
  it("should check and refresh the Core through the TLS proxy", async () => {
    mocks.tlsProxy = TLS_PROXY;
    onTestFinished(() => {
      mocks.tlsProxy = undefined;
    });
    const urls = captureFetchURLs();
    const core = { ...BRAVO, insecure: false, cnsa2: true };
    const check = `${TLS_PROXY}/cnsa2/${core.host}/${core.port}/api/v1/connectivity/check`;
    const checks = (): number => urls().filter((url) => url === check).length;
    await renderList([core], core);
    await waitFor(() => expect(checks()).toBeGreaterThan(0));
    const before = checks();
    fireEvent.contextMenu(await screen.findByText("Bravo"));
    fireEvent.click(await screen.findByText("Refresh connection"));
    await waitFor(() => expect(checks()).toBeGreaterThan(before));
  });

  it("should show why the proxy did not start in the status tooltip", async () => {
    mocks.tlsProxyError = TLS_PROXY_ERROR;
    onTestFinished(() => {
      mocks.tlsProxyError = undefined;
    });
    const urls = captureFetchURLs();
    const core = { ...BRAVO, insecure: false, cnsa2: true };
    await renderList([core], core);
    fireEvent.pointerOver(await screen.findByText("Unreachable"), {
      pointerType: "mouse",
    });
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText("CNSA 2.0 proxy not running")).toBeTruthy();
    expectProxyReason(tooltip);
    expect(urls().filter((url) => url.includes("connectivity/check"))).toEqual([]);
  });

  it("should report why the proxy did not start on a refresh", async () => {
    mocks.tlsProxyError = TLS_PROXY_ERROR;
    onTestFinished(() => {
      mocks.tlsProxyError = undefined;
    });
    const core = { ...BRAVO, insecure: false, cnsa2: true };
    const statuses = await renderListWithStatuses([core], core);
    fireEvent.contextMenu(await screen.findByText("Bravo"));
    fireEvent.click(await screen.findByText("Refresh connection"));
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: "Bravo",
          message: "CNSA 2.0 proxy not running",
        }),
      ),
    );
  });

  describe("a Core with a certificate that the Console does not trust", () => {
    const core = { ...BRAVO, insecure: false, ca: "a1".repeat(32) };
    beforeEach(() => {
      mockIPC((cmd) => (cmd === "core_certificate" ? { state: "changed" } : undefined));
    });
    // Unmount first, so that a late effect does not call the cleared mock.
    afterEach(() => {
      cleanup();
      clearMocks();
    });

    it("should label the Core and explain it in the status tooltip", async () => {
      await renderList([core], core);
      fireEvent.pointerOver(await screen.findByText("Not trusted"), {
        pointerType: "mouse",
      });
      const tooltip = await screen.findByRole("tooltip");
      expect(
        within(tooltip).getByText("The certificate of the Core changed"),
      ).toBeTruthy();
    });

    it("should report the certificate on a refresh", async () => {
      const statuses = await renderListWithStatuses([core], core);
      fireEvent.contextMenu(await screen.findByText("Bravo"));
      fireEvent.click(await screen.findByText("Refresh connection"));
      await waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            variant: "error",
            name: "Bravo",
            message: "The certificate of the Core changed",
          }),
        ),
      );
    });
  });
});

describe("Core List against a live Core", () => {
  disableActEnvironment();

  it("should report a refreshed connection to a reachable Core", async () => {
    const statuses = await renderListWithStatuses([ALPHA], ALPHA);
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

describe("removing a Core", () => {
  disableActEnvironment();

  const remove = async (name: string): Promise<void> => {
    fireEvent.contextMenu(await screen.findByText(name));
    fireEvent.click(await screen.findByText("Remove"));
    fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
  };

  const openSession = async () =>
    await auth.createSession(
      auth.createTokenlessClient({ ...testCoreAddress(), insecure: true }),
      { method: "password", ...TEST_CREDENTIALS },
    );

  const createSessionReader = (): (() => Promise<string[]>) => {
    const client = createTestClient();
    return async () => (await client.auth.sessions.retrieve()).map(({ key }) => key);
  };

  it("should end the session and delete the saved token", async () => {
    const { token, session } = await openSession();
    const open = createSessionReader();
    expect(await open()).toContain(session.key);
    const deleted = stubKeychain(() => token);
    await renderList([ALPHA, BRAVO]);
    await remove("Alpha");
    await waitFor(() =>
      expect(deleted()).toEqual([{ account: keychainAccount(ALPHA) }]),
    );
    await expect.poll(open).not.toContain(session.key);
  });

  it("should end the session when the keychain cannot delete the token", async () => {
    const { token, session } = await openSession();
    const open = createSessionReader();
    mockIPC((cmd) => {
      if (cmd === "keychain_delete") throw new Error("keychain locked");
      return cmd === "keychain_get" ? token : undefined;
    });
    onTestFinished(() => {
      cleanup();
      clearMocks();
    });
    const statuses = await renderListWithStatuses([ALPHA, BRAVO]);
    await remove("Alpha");
    await expect.poll(open).not.toContain(session.key);
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          name: "Alpha",
          message: "Failed to forget the session",
        }),
      ),
    );
  });

  it("should remove a Core that does not answer and delete its token", async () => {
    const deleted = stubKeychain(() => "sys_token");
    const statuses = await renderListWithStatuses([ALPHA, BRAVO]);
    await remove("Bravo");
    await waitFor(() => expect(screen.queryByText("Bravo")).toBeNull());
    await waitFor(() =>
      expect(deleted()).toEqual([{ account: keychainAccount(BRAVO) }]),
    );
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: "Bravo",
          message: "Failed to end session",
        }),
      ),
    );
  });

  it("should delete the token when the keychain cannot read it", async () => {
    const deleted = stubKeychain(() => {
      throw new Error("keychain locked");
    });
    const statuses = await renderListWithStatuses([ALPHA, BRAVO]);
    await remove("Alpha");
    await waitFor(() =>
      expect(deleted()).toEqual([{ account: keychainAccount(ALPHA) }]),
    );
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          name: "Alpha",
          message: "Failed to end session",
          description: expect.stringMatching(/stays open .* keychain locked/),
        }),
      ),
    );
  });
});
