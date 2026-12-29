// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, installation, MissingCredentialsError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { clearMocks, mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri"; tlsProxy?: string } => ({
  engine: "tauri",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Auth } from "@/feature/auth";
import { findButton } from "@/platform/modals/testutil";
import type { Trust } from "@/platform/trust";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import {
  captureFetchURLs,
  createStatusConsoleWrapper,
  type TestStore,
  TLS_PROXY,
} from "@/testutil";

const client = createTestClient();

const LOGGED_OUT: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "error",
  message: "Failed to authenticate",
  details: {
    ...connection.DEFAULT_STATUS.details,
    reason: "auth",
    error: new MissingCredentialsError("no credentials"),
  },
};

const CA = "a1".repeat(32);
const CODE = installation.certificateCode(CA);
const MATCH = "The codes match";

// A dead port: only the read of the certificate gets an answer, from the command.
const CORE = createCore("alpha", {
  name: "Alpha",
  host: "core.lan",
  port: 9098,
  insecure: false,
  password: "",
});

/**
 * Answers each read of the certificate of the Core. The answer gets the CA that a
 * person accepted for it.
 */
const answerCertificate = (answer: (accepted?: string) => Trust.Certificate): void => {
  mockWindows("main");
  mockIPC((cmd, args) =>
    cmd === "core_certificate"
      ? answer((args as { accepted?: string }).accepted)
      : undefined,
  );
};

/** Answers as the desktop shell does for a Core that sends the CA. */
const sendCA = (): void =>
  answerCertificate((accepted) =>
    accepted === CA ? { state: "trusted" } : { state: "unknown", ca: CA },
  );

const renderLogin = async (core: Session.Core.Core = CORE): Promise<TestStore> => {
  const { wrapper, store } = await createStatusConsoleWrapper({
    client,
    status: LOGGED_OUT,
    preloadedState: createCoreState([core], core.key),
  });
  render(
    <Auth.ConnectionGuard>
      <span>workspace</span>
    </Auth.ConnectionGuard>,
    { wrapper },
  );
  return store;
};

const saved = (store: TestStore): Session.Core.Core | undefined =>
  Session.Core.selectState(store.getState(), CORE.key);

// Unmount first, so that a late effect does not call the cleared mock.
afterEach(() => {
  cleanup();
  clearMocks();
  mocks.engine = "tauri";
  mocks.tlsProxy = undefined;
});

describe("the certificate of a Core at login", () => {
  it("should ask to compare the code before it shows a password field", async () => {
    sendCA();
    const store = await renderLogin();
    expect(await screen.findByText(CODE)).toBeTruthy();
    expect(screen.queryByText("Log in")).toBeNull();
    expect(document.querySelector("input[type=password]")).toBeNull();
    expect(saved(store)?.ca).toBeUndefined();
  });

  it("should trust the CA and show the login once the codes match", async () => {
    mocks.tlsProxy = TLS_PROXY;
    const urls = captureFetchURLs();
    sendCA();
    const store = await renderLogin();
    fireEvent.click(await screen.findByText(MATCH));
    expect(await screen.findByText("Log in")).toBeTruthy();
    expect(saved(store)?.ca).toBe(CA);
    await waitFor(() =>
      expect(urls()).toContain(
        `${TLS_PROXY}/ca=${CA}/core.lan/9098/api/v1/auth/methods`,
      ),
    );
  });

  it("should move a Core saved without TLS to TLS once the codes match", async () => {
    sendCA();
    const store = await renderLogin({ ...CORE, insecure: true });
    fireEvent.click(await screen.findByText(MATCH));
    await waitFor(() =>
      expect(saved(store)).toMatchObject({ ca: CA, insecure: false }),
    );
  });

  it("should never offer to accept a certificate that changed", async () => {
    answerCertificate(() => ({ state: "changed" }));
    const store = await renderLogin({ ...CORE, ca: CA });
    expect(await screen.findByText("The certificate of the Core changed")).toBeTruthy();
    expect(findButton("Edit connection")).toBeTruthy();
    expect(screen.queryByText(MATCH)).toBeNull();
    expect(screen.queryByText("Log in")).toBeNull();
    expect(saved(store)?.ca).toBe(CA);
  });

  it("should show the login after a retry finds a trusted certificate", async () => {
    let state: "expired" | "trusted" = "expired";
    answerCertificate(() => ({ state }));
    await renderLogin();
    await screen.findByText("The certificate of the Core ended");
    state = "trusted";
    fireEvent.click(findButton("Try again"));
    expect(await screen.findByText("Log in")).toBeTruthy();
  });

  it("should leave the certificate to the browser on the web", async () => {
    mocks.engine = "web";
    sendCA();
    await renderLogin();
    expect(await screen.findByText("Log in")).toBeTruthy();
    expect(screen.queryByText(CODE)).toBeNull();
  });
});
