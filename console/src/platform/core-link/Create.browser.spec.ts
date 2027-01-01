// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  NotFoundError,
  PathError,
  type Synnax,
  ValidationError,
} from "@synnaxlabs/client";
import {
  CERTIFICATE,
  createTestClient,
  testClientParams,
  testCoreAddress,
} from "@synnaxlabs/client/testutil";
import { Synnax as PSynnax } from "@synnaxlabs/pluto";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactNode } from "react";
import { assert, beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";

import { CoreLink } from "@/platform/core-link";
import { createIdleLink, deleteMade } from "@/platform/core-link/testutil";
import {
  pressSubmit,
  renderModalOpener,
  type RenderModalOpenerOptions,
} from "@/platform/modals/testutil";
import { findOption } from "@/platform/picker/testutil";
import { selectFromDropdown } from "@/platform/task/testutil";
import { createCore, createCoreState } from "@/session/core/testutil";
import {
  createConnectedConsoleWrapper,
  createConsoleWrapper,
  findDialogTriggerByText,
  TLS_PROXY,
} from "@/testutil";

interface Mocks {
  engine: "web" | "tauri";
  coreEmbedded?: boolean;
  tlsProxy?: string;
}

const mocks = vi.hoisted((): Mocks => ({
  engine: "web",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

const client = createTestClient();

// The answer to Link takes several calls to both Cores.
const CONNECT_WAIT = { timeout: 10_000 };

// The dialog gives a Core that is silent 10 seconds to answer.
const SILENCE_WAIT = { timeout: 15_000 };

const type = (name: string | RegExp, value: string): void => {
  const input = screen.getByRole("textbox", { name });
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

/** Answers each check of a Core as one that has no name, until restore. */
const serveNoName = () => {
  const real = globalThis.fetch;
  const spy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const response = await real(input, init);
    const url = input instanceof Request ? input.url : input.toString();
    if (!url.endsWith("/connectivity/check")) return response;
    const { name: _, ...rest } = await response.json();
    return new Response(JSON.stringify(rest), { headers: response.headers });
  });
  const restore = () => spy.mockRestore();
  onTestFinished(restore);
  return restore;
};

const NAMES_THERE = "The other Core has no name yet. It gets this one.";

interface OpenOptions extends Pick<RenderModalOpenerOptions, "preloadedState"> {
  here?: Synnax;
  /** The name of this Core. An empty one means that it has none. */
  coreName?: string;
}

/** Opens the dialog in a Console that is connected to its Core. */
const openDialog = async ({
  here = client,
  coreName = "Core B",
  preloadedState,
}: OpenOptions = {}) => {
  const status = await here.connect();
  assert(status.variant !== "error");
  const connectionStatus = { ...status, details: { ...status.details, coreName } };
  const handle = await renderModalOpener(CoreLink.useCreateModal, [], {
    client: here,
    preloadedState,
    createWrapper: async (params) =>
      await createConsoleWrapper({ ...params, connectionStatus }),
  });
  await screen.findByRole("dialog");
  return handle;
};

/** Opens the dialog in a Console that follows the live connection to its Core. */
const openLiveDialog = async () => {
  let here: Synnax | null = null;
  let coreName: string | undefined;
  const provider = ({ children }: PropsWithChildren): ReactNode => {
    here = PSynnax.use();
    ({ coreName } = PSynnax.useConnectionStatus().details);
    return children;
  };
  const { reopen } = await renderModalOpener(CoreLink.useCreateModal, [], {
    provider,
    createWrapper: async (params) =>
      await createConnectedConsoleWrapper({
        ...params,
        connParams: testClientParams(),
      }),
  });
  await screen.findByRole("dialog");
  const connected = await vi.waitFor(() => {
    assert(here != null);
    return here;
  });
  return { here: connected, getCoreName: () => coreName, reopen };
};

const awaitSavedLogin = async (): Promise<void> => {
  await screen.findByRole("button", { name: "This login" });
  // The dialog selects the saved login right after it offers it.
  await waitFor(() =>
    expect(screen.queryByRole("textbox", { name: /Username/ })).toBeNull(),
  );
};

/**
 * Fills in the dialog for the test Core, which the Console has a login for. The specs
 * share that Core, so each one gives this Core its own name.
 */
const fillKnownCore = async (
  here: Synnax,
  name: string,
  coreName: string = uniqueName("Core B"),
) => {
  onTestFinished(async () => await deleteMade(client, [name, coreName]));
  const { host, port } = testCoreAddress();
  const login = createTestClient();
  await login.connect();
  const there = createCore("Central", { host, port, token: login.auth.token });
  const { result } = await openDialog({
    here,
    coreName,
    preloadedState: createCoreState([there]),
  });
  expect(screen.queryByText("This login")).toBeNull();
  type("Name", name);
  type(/Host/, host);
  type(/Port/, String(port));
  await awaitSavedLogin();
  return { login, result };
};

describe("CoreLink.useCreateModal", () => {
  beforeAll(async () => {
    await client.core.rename("Core B");
  });

  it("should say what it makes on the other Core", async () => {
    await openDialog();
    expect(
      screen.getByText(
        "Makes the user Core B on the other Core with the built-in role Managing Core. It can change data and setup there, update and restart that Core, and read its log. It cannot change its users, roles, links, or license.",
      ),
    ).toBeTruthy();
    type("Name", "Central");
    expect(
      await screen.findByText(
        "Makes the user Core B on Central with the built-in role Managing Core. It can change data and setup there, update and restart that Core, and read its log. It cannot change its users, roles, links, or license.",
      ),
    ).toBeTruthy();
    expect(
      screen.getByText("Makes the user Central here with the built-in role Viewer."),
    ).toBeTruthy();
  });

  it("should make no user when the person has an API key", async () => {
    await openDialog();
    fireEvent.click(screen.getByRole("button", { name: "API key" }));
    expect(
      await screen.findByText(
        "This Core can do on the other Core what the user of the API key can.",
      ),
    ).toBeTruthy();
    expect(screen.queryByText(/^Makes the user/)).toBeNull();
  });

  it("should offer the login that this Console holds for the other Core", async () => {
    const { login, result } = await fillKnownCore(client, uniqueName("Central"));
    pressSubmit();
    const key = await result();
    assert(key != null);
    // The login stays with the Console that holds it.
    await login.users.retrieve({});
  });

  it("should keep a login that the person typed before the address", async () => {
    const { host, port } = testCoreAddress();
    const there = createCore("Central", { host, port, token: "saved" });
    await openDialog({ preloadedState: createCoreState([there]) });
    type(/Username/, "operator");
    type(/Host/, host);
    type(/Port/, String(port));
    await screen.findByRole("button", { name: "This login" });
    const username = screen.getByRole<HTMLInputElement>("textbox", {
      name: /Username/,
    });
    expect(username.value).toEqual("operator");
  });

  it("should name what is missing and stay open", async () => {
    await openDialog();
    pressSubmit();
    expect(await screen.findByText("Host is required")).toBeTruthy();
    expect(screen.getByText("Username is required")).toBeTruthy();
    expect(screen.getByText("Password is required")).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });

  it("should ask for the name of this Core when it has none", async () => {
    await openDialog({ coreName: "" });
    pressSubmit();
    expect(await screen.findByText("Name is required")).toBeTruthy();
    type(/^Name.+/, "Core B");
    expect(await screen.findByText(/^Makes the user Core B on/)).toBeTruthy();
  });

  it("should not take spaces for the name of this Core", async () => {
    await openDialog({ coreName: "" });
    type(/^Name.+/, "  ");
    pressSubmit();
    await screen.findByText("Name is required");
  });

  it("should take a name that this Core got since the last check", async () => {
    const restore = serveNoName();
    const { reopen } = await openLiveDialog();
    expect(screen.getByRole("textbox", { name: /^Name.+/ })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /Cancel/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    restore();
    reopen();
    expect(await screen.findByText(/^Makes the user Core B on/)).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: /^Name.+/ })).toBeNull();
  });

  it("should keep a name that the person typed when this Core gets one", async () => {
    const restore = serveNoName();
    const { here, getCoreName } = await openLiveDialog();
    type(/^Name.+/, "Engine 9");
    restore();
    here.connection.retryNow();
    await waitFor(() => expect(getCoreName()).toEqual("Core B"));
    const field = screen.getByRole<HTMLInputElement>("textbox", { name: /^Name.+/ });
    expect(field.value).toEqual("Engine 9");
    expect(screen.getByText(/^Makes the user Engine 9 on/)).toBeTruthy();
  });

  it("should show a name that another link has on the name field", async () => {
    const name = uniqueName("Central");
    await createIdleLink(client, name);
    await fillKnownCore(client, name);
    pressSubmit();
    expect(
      await screen.findByText(`a link named ${name} already exists`, {}, CONNECT_WAIT),
    ).toBeTruthy();
    const field = screen.getByRole("textbox", { name: "Name" });
    expect(field.getAttribute("aria-invalid")).toEqual("true");
  });

  it("should name the other Core when that one has the name of this Core", async () => {
    const name = uniqueName("Central");
    const coreName = uniqueName("Core B");
    await createIdleLink(client, coreName);
    await fillKnownCore(client, name, coreName);
    pressSubmit();
    expect(
      await screen.findByText(
        `${name} already has a link named ${coreName}. Delete it on ${name}, or give this Core another name.`,
        {},
        CONNECT_WAIT,
      ),
    ).toBeTruthy();
    // Another name for the link does not help.
    const field = screen.getByRole("textbox", { name: "Name" });
    expect(field.getAttribute("aria-invalid")).toBeNull();
  });

  it("should not show a refused Core name on the name field", async () => {
    const refusal = "is empty: name this Core first";
    const refusing = createTestClient();
    vi.spyOn(refusing.links, "create").mockRejectedValue(
      new PathError(["core", "name"], new ValidationError(refusal)),
    );
    await fillKnownCore(refusing, uniqueName("Central"));
    pressSubmit();
    expect(
      await screen.findByText(`core.name: ${refusal}`, {}, CONNECT_WAIT),
    ).toBeTruthy();
    expect(screen.queryByText(refusal)).toBeNull();
  });

  it("should say that a Core without a name gets the one of the link", async () => {
    serveNoName();
    await fillKnownCore(client, uniqueName("Central"));
    expect(await screen.findByText(NAMES_THERE)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "API key" }));
    await waitFor(() => expect(screen.queryByText(NAMES_THERE)).toBeNull());
  });

  it("should not say that a Core gets a name that it has", async () => {
    await fillKnownCore(client, uniqueName("Central"));
    // The check of the address starts after the typing and takes one round trip.
    await expect(
      screen.findByText(NAMES_THERE, {}, { timeout: 1500 }),
    ).rejects.toThrow();
  });

  it("should ask for a name when neither Core gives one", async () => {
    serveNoName();
    await fillKnownCore(client, "");
    await screen.findByText(NAMES_THERE);
    pressSubmit();
    expect(
      await screen.findByText(
        "Enter a name. The other Core has none.",
        {},
        CONNECT_WAIT,
      ),
    ).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });

  it("should show why a login failed", async () => {
    const { host, port } = testCoreAddress();
    await openDialog();
    type("Name", uniqueName("Central"));
    type(/Host/, host);
    type(/Port/, String(port));
    type(/Username/, "nobody");
    fireEvent.change(document.querySelector("input[type=password]")!, {
      target: { value: "wrong" },
    });
    pressSubmit();
    expect(
      await screen.findByText("Incorrect username or password.", {}, CONNECT_WAIT),
    ).toBeTruthy();
  });

  it("should offer an API key when this Console cannot reach the Core", async () => {
    await openDialog();
    type("Name", uniqueName("Central"));
    type(/Host/, "127.0.0.1");
    type(/Port/, "9999");
    type(/Username/, "operator");
    fireEvent.change(document.querySelector("input[type=password]")!, {
      target: { value: "typed" },
    });
    pressSubmit();
    await screen.findByText(
      "This Console cannot reach a Core at 127.0.0.1:9999. If this Core can reach it, " +
        "log in with an API key.",
      {},
      CONNECT_WAIT,
    );
    screen.getByRole("dialog");
  });

  it("should not wait for a Core that never answers a saved login", async () => {
    const real = globalThis.fetch;
    const spy = vi.spyOn(globalThis, "fetch").mockImplementation((input, init) => {
      const url = input instanceof Request ? input.url : input.toString();
      if (!url.includes(":9998/")) return real(input, init);
      return new Promise(() => {});
    });
    onTestFinished(() => spy.mockRestore());
    const there = createCore("Central", {
      host: "127.0.0.1",
      port: 9998,
      token: "saved",
    });
    await openDialog({ preloadedState: createCoreState([there]) });
    type("Name", uniqueName("Central"));
    type(/Host/, there.host);
    type(/Port/, String(there.port));
    await awaitSavedLogin();
    pressSubmit();
    await screen.findByText(
      "This Console cannot reach a Core at 127.0.0.1:9998. If this Core can reach it, " +
        "log in with an API key.",
      {},
      SILENCE_WAIT,
    );
  }, 30_000);

  describe("a chosen CA certificate in the desktop Console", () => {
    /**
     * Opens the dialog for a Core that this Console does not know, and chooses a CA
     * certificate for it. The Core answers through the TLS proxy only, without a name.
     * @param sendsCA - Whether that Core sends the chosen CA certificate. Null when it
     * does not answer.
     */
    const chooseCA = async (sendsCA: boolean | null) => {
      // The client of an earlier spec can still try to log in to its own address.
      const host = `${id.create().toLowerCase()}.lan`;
      const { ca, name } = await client.certificates
        .create({
          name: uniqueName("Central CA"),
          source: "stored",
          pem: CERTIFICATE.pem,
        })
        .then(({ details, name }) => ({ ca: details?.sha256, name }));
      assert(ca != null);
      mocks.engine = "tauri";
      mocks.tlsProxy = TLS_PROXY;
      mockIPC((command, args) => {
        if (command !== "core_certificate") return undefined;
        expect(args).toMatchObject({ host, port: 9098, accepted: ca });
        if (sendsCA == null) return new Promise(() => {});
        return { state: sendsCA ? "trusted" : "changed" };
      });
      const urls: string[] = [];
      const real = globalThis.fetch;
      const spy = vi
        .spyOn(globalThis, "fetch")
        .mockImplementation(async (input, init) => {
          const url = input instanceof Request ? input.url : input.toString();
          if (!url.includes(host)) return await real(input, init);
          urls.push(url);
          if (!url.startsWith(TLS_PROXY) || !url.endsWith("/connectivity/check"))
            throw new TypeError("Failed to fetch");
          const answer = await real(
            `http://${testCoreAddress().host}:${testCoreAddress().port}/api/v1/connectivity/check`,
            init,
          );
          const { name: _, ...rest } = await answer.json();
          return new Response(JSON.stringify(rest), { headers: answer.headers });
        });
      onTestFinished(() => {
        cleanup();
        clearMocks();
        spy.mockRestore();
        mocks.engine = "web";
        mocks.tlsProxy = undefined;
        mocks.coreEmbedded = undefined;
      });
      await openDialog();
      type("Name", uniqueName("Central"));
      type(/Host/, host);
      type(/Port/, "9098");
      fireEvent.click(screen.getByRole("button", { name: "TLS" }));
      await selectFromDropdown("System roots", "Certificate authority");
      fireEvent.click(await findDialogTriggerByText("Select a certificate"));
      fireEvent.click(await findOption("certificate", name));
      return { ca, host, urls };
    };

    const logIn = (): void => {
      type(/Username/, "operator");
      fireEvent.change(document.querySelector("input[type=password]")!, {
        target: { value: "typed" },
      });
      pressSubmit();
    };

    it.each([
      ["the Console", false],
      ["Synnax Desktop", true],
    ])("should log in from %s to a Core that sends it", async (_, coreEmbedded) => {
      mocks.coreEmbedded = coreEmbedded;
      const { ca, host, urls } = await chooseCA(true);
      logIn();
      await waitFor(
        () =>
          expect(urls).toContain(
            `${TLS_PROXY}/ca=${ca}/${host}/9098/api/v1/auth/session/create`,
          ),
        CONNECT_WAIT,
      );
      expect(urls.filter((url) => /^https:.*\/auth\//.test(url))).toEqual([]);
    });

    it("should say that a Core that sends it has no name yet", async () => {
      await chooseCA(true);
      await screen.findByText(NAMES_THERE, {}, CONNECT_WAIT);
    });

    it("should leave a Core that does not send it to the system", async () => {
      const { host, urls } = await chooseCA(false);
      logIn();
      await screen.findByText(
        new RegExp(`cannot reach a Core at ${host}:9098`),
        {},
        CONNECT_WAIT,
      );
      expect(urls).not.toEqual([]);
      expect(urls.filter((url) => url.startsWith(TLS_PROXY))).toEqual([]);
    });

    it("should count the read of its certificate in the limit of the login", async () => {
      const { host } = await chooseCA(null);
      logIn();
      await screen.findByText(
        new RegExp(`cannot reach a Core at ${host}:9098`),
        {},
        SILENCE_WAIT,
      );
    }, 30_000);

    it("should log in without the chosen certificate when it cannot read it", async () => {
      const { host, urls } = await chooseCA(true);
      const read = vi
        .spyOn(client.certificates, "retrieve")
        .mockRejectedValue(new NotFoundError("no certificate"));
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      onTestFinished(() => {
        read.mockRestore();
        warn.mockRestore();
      });
      logIn();
      await screen.findByText(
        new RegExp(`cannot reach a Core at ${host}:9098`),
        {},
        CONNECT_WAIT,
      );
      expect(warn).toHaveBeenCalledWith(
        "Failed to read the chosen CA certificate",
        expect.any(NotFoundError),
      );
      expect(urls).toContain(`https://${host}:9098/api/v1/auth/session/create`);
    });
  });

  it("should show why the other Core refused the link", async () => {
    const { host, port } = testCoreAddress();
    const name = uniqueName("Central");
    const secret = await client.secrets.create({
      name: uniqueName("API key"),
      source: "stored",
      value: "wrong",
    });
    await openDialog();
    type("Name", name);
    type(/Host/, host);
    type(/Port/, String(port));
    fireEvent.click(screen.getByRole("button", { name: "API key" }));
    fireEvent.click(await findDialogTriggerByText("Select a secret"));
    fireEvent.click(await findOption("secret", secret.name));
    pressSubmit();
    expect(
      await screen.findByText(
        new RegExp(`^${name} refused the API key`),
        {},
        CONNECT_WAIT,
      ),
    ).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });
});
