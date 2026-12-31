// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { expectNarrowPort } from "@/platform/address/testutil";
import { Core } from "@/platform/core";
import {
  connectHostInput,
  connectNameInput,
  connectPortInput,
  fillConnectForm,
} from "@/platform/core/testutil";
import {
  findButton,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import type { Runtime } from "@/session/runtime";
import {
  type ConsolePreloadedState,
  expectProxyReason,
  findDialogTriggerByText,
  TLS_PROXY,
  TLS_PROXY_ERROR,
} from "@/testutil";

const mocks = vi.hoisted(
  (): {
    engine: "web" | "tauri";
    coreSelectable: boolean;
    tlsProxy?: string;
    tlsProxyError?: Runtime.TLSProxyError;
  } => ({
    engine: "web",
    coreSelectable: true,
  }),
);

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

const openConnect = async (
  args: [] | [Core.ConnectModalParams],
  preloadedState: ConsolePreloadedState = createCoreState([]),
): Promise<ModalOpenerHandle<void>> => {
  const handle = await renderModalOpener(Core.useConnectModal, args, {
    preloadedState,
  });
  await waitFor(() => expect(connectNameInput()).toBeTruthy());
  return handle;
};

const CA = "a1".repeat(32);

// Picks a value of the Security select, which shows shown.
const pickSecurity = async (shown: string, value: string): Promise<void> => {
  fireEvent.click(await findDialogTriggerByText(shown));
  fireEvent.click(await screen.findByRole("option", { name: value }));
  await findDialogTriggerByText(value);
};

// Opens the Security select, which shows shown, and returns the names of its values.
const securityValues = async (shown: string): Promise<string[]> => {
  fireEvent.click(await findDialogTriggerByText(shown));
  const options = await screen.findAllByRole("option");
  return options.map((o) => o.textContent);
};

const savedCore = (
  store: ModalOpenerHandle<void>["store"],
  name: string,
): Session.Core.Core | undefined =>
  Object.values(store.getState()[Session.Core.SLICE_NAME].cores).find(
    (c) => c.name === name,
  );

describe("useConnectModal", () => {
  describe("edit mode", () => {
    it("should prefill the form from the edited Core", async () => {
      const alpha = createCore("Alpha", { host: "alpha.host" });
      await openConnect([{ coreKey: alpha.key }], createCoreState([alpha]));
      expect(connectNameInput().value).toEqual("Alpha");
      expect(connectHostInput().value).toEqual("alpha.host");
      expect(findButton("Save")).toBeTruthy();
    });

    it.each([
      [true, false, "None"],
      [false, false, "TLS"],
      [false, true, "TLS (CNSA 2.0)"],
    ])("should show insecure %s and cnsa2 %s as %s", async (insecure, cnsa2, shown) => {
      mocks.engine = "tauri";
      onTestFinished(() => {
        mocks.engine = "web";
      });
      const alpha = createCore("Alpha", { insecure, cnsa2 });
      await openConnect([{ coreKey: alpha.key }], createCoreState([alpha]));
      expect(await findDialogTriggerByText(shown)).toBeTruthy();
    });
  });

  describe("validation", () => {
    it("should keep the modal open and dispatch nothing when required fields are empty", async () => {
      const { store } = await openConnect([]);
      fireEvent.click(findButton("Connect"));
      await waitFor(() => expect(screen.getByText("Host is required")).toBeTruthy());
      expect(screen.getByText("Name is required")).toBeTruthy();
      expect(connectNameInput()).toBeTruthy();
      expect(
        Object.values(store.getState()[Session.Core.SLICE_NAME].cores),
      ).toHaveLength(0);
    });

    // A name is a label, not an identity, so two Cores may share one.
    it("should add a Core whose name another Core already uses", async () => {
      const { store } = await openConnect(
        [],
        createCoreState([createCore("c1", { name: "Existing" })]),
      );
      fillConnectForm("Existing", "localhost", "9090");
      fireEvent.click(findButton("Connect"));
      await waitFor(() =>
        expect(
          Object.values(store.getState()[Session.Core.SLICE_NAME].cores),
        ).toHaveLength(2),
      );
    });
  });

  describe("port", () => {
    it("should hold a typed port to the TCP port range", async () => {
      const { store } = await openConnect([]);
      fillConnectForm("PortTest", "localhost", "70000");
      fireEvent.click(findButton("Connect"));
      await waitFor(() => expect(savedCore(store, "PortTest")?.port).toEqual(65535));
    });

    it("should wrap the error of a stored port above the range under the input", async () => {
      const alpha = createCore("Alpha", { port: 70000 });
      await openConnect([{ coreKey: alpha.key }], createCoreState([alpha]));
      const width = () => connectPortInput().getBoundingClientRect().width;
      const before = width();
      fireEvent.click(findButton("Save"));
      const message = await screen.findByText("Port must be between 1 and 65535");
      expect(width()).toEqual(before);
      const frame = connectPortInput().closest(".lyra-input");
      if (frame == null) throw new Error("the port input has no frame");
      expect(message.getBoundingClientRect().right).toBeLessThanOrEqual(
        frame.getBoundingClientRect().right,
      );
    });

    it("should be narrow and fit the top port", async () => {
      await openConnect([]);
      fillConnectForm("PortTest", "localhost", "65535");
      const input = connectPortInput();
      await waitFor(() => expect(input.value).toEqual("65535"));
      expectNarrowPort(input);
    });
  });

  describe("CNSA 2.0", () => {
    afterEach(() => {
      mocks.engine = "web";
      mocks.tlsProxy = undefined;
      mocks.tlsProxyError = undefined;
    });

    it("should not offer CNSA 2.0 in a browser", async () => {
      await openConnect([]);
      expect(await securityValues("TLS")).toEqual(["None", "TLS"]);
    });

    it("should offer CNSA 2.0 on desktop", async () => {
      mocks.engine = "tauri";
      mocks.tlsProxy = TLS_PROXY;
      await openConnect([]);
      expect(await securityValues("TLS")).toEqual(["None", "TLS", "TLS (CNSA 2.0)"]);
    });

    it("should not offer CNSA 2.0 on desktop when the proxy did not start", async () => {
      mocks.engine = "tauri";
      await openConnect([]);
      expect(await securityValues("TLS")).toEqual(["None", "TLS"]);
    });

    it("should show why the proxy did not start", async () => {
      mocks.engine = "tauri";
      mocks.tlsProxyError = TLS_PROXY_ERROR;
      await openConnect([]);
      const trigger = await findDialogTriggerByText("TLS");
      expect(trigger.getAttribute("aria-invalid")).toBeNull();
      const reason = document.getElementById(
        trigger.getAttribute("aria-describedby") ?? "",
      );
      assertDefined(reason, "The reason does not show");
      expectProxyReason(reason);
      const dialog = screen.getByRole("dialog");
      const { width } = dialog.getBoundingClientRect();
      expect(reason.offsetWidth).toBeGreaterThan(width / 2);
      reason.style.display = "none";
      expect(dialog.getBoundingClientRect().width).toBe(width);
      reason.style.display = "";
      expect(await securityValues("TLS")).toEqual(["None", "TLS", "TLS (CNSA 2.0)"]);
    });

    it("should mark CNSA 2.0 as an error when the proxy did not start", async () => {
      mocks.engine = "tauri";
      mocks.tlsProxyError = TLS_PROXY_ERROR;
      const alpha = createCore("Alpha", { insecure: false, cnsa2: true });
      await openConnect([{ coreKey: alpha.key }], createCoreState([alpha]));
      const trigger = await findDialogTriggerByText("TLS (CNSA 2.0)");
      expect(trigger.getAttribute("aria-invalid")).toEqual("true");
    });

    it("should let the user pick CNSA 2.0 again for an edited CNSA 2.0 Core", async () => {
      const alpha = createCore("Alpha", { insecure: false, cnsa2: true });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha]),
      );
      await pickSecurity("TLS (CNSA 2.0)", "TLS");
      expect(await securityValues("TLS")).toEqual(["None", "TLS", "TLS (CNSA 2.0)"]);
      fireEvent.click(await screen.findByRole("option", { name: "TLS (CNSA 2.0)" }));
      await findDialogTriggerByText("TLS (CNSA 2.0)");
      fireEvent.click(findButton("Save"));
      await waitFor(() => expect(savedCore(store, "Alpha")?.cnsa2).toBe(true));
    });

    it("should keep CNSA 2.0 for an edited CNSA 2.0 Core in a browser", async () => {
      const alpha = createCore("Alpha", { insecure: false, cnsa2: true });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha]),
      );
      fireEvent.click(findButton("Save"));
      await waitFor(() => expect(savedCore(store, "Alpha")?.cnsa2).toBe(true));
    });
  });

  describe("plain text warning", () => {
    const WARNING = /others on the network can read your password/;

    it("should warn about a remote Core without TLS, and stop at TLS", async () => {
      await openConnect([]);
      fillConnectForm("Remote", "10.0.0.4", "9090");
      expect(screen.queryByText(WARNING)).toBeNull();
      await pickSecurity("TLS", "None");
      expect(await screen.findByText(WARNING)).toBeTruthy();
      await pickSecurity("None", "TLS");
      await waitFor(() => expect(screen.queryByText(WARNING)).toBeNull());
    });

    it("should follow the host, and not warn for a loopback address", async () => {
      await openConnect([]);
      await pickSecurity("TLS", "None");
      expect(screen.queryByText(WARNING)).toBeNull();
      fillConnectForm("Local", "core.example.com", "9090");
      expect(await screen.findByText(WARNING)).toBeTruthy();
      fillConnectForm("Local", "127.0.0.1", "9090");
      await waitFor(() => expect(screen.queryByText(WARNING)).toBeNull());
    });
  });

  describe("submission", () => {
    it("should add the Core and close the modal after connecting", async () => {
      const { store } = await openConnect([]);
      fillConnectForm("SubmitTest", "localhost", "9091");
      fireEvent.click(findButton("Connect"));
      await waitFor(() => {
        const created = Object.values(
          store.getState()[Session.Core.SLICE_NAME].cores,
        ).find((c) => c.name === "SubmitTest");
        expect(created).toBeDefined();
        expect(created?.host).toEqual("localhost");
        expect(created?.port).toEqual(9091);
      });
      await waitFor(() => expect(screen.queryByLabelText(/^Name/)).toBeNull());
    });

    it("should save a new Core with TLS by default", async () => {
      const { store } = await openConnect([]);
      fillConnectForm("TLSTest", "localhost", "9092");
      fireEvent.click(findButton("Connect"));
      await waitFor(() =>
        expect(savedCore(store, "TLSTest")).toMatchObject({
          insecure: false,
          cnsa2: false,
        }),
      );
    });

    it("should save None as insecure", async () => {
      const { store } = await openConnect([]);
      fillConnectForm("TLSTest", "localhost", "9092");
      await pickSecurity("TLS", "None");
      fireEvent.click(findButton("Connect"));
      await waitFor(() =>
        expect(savedCore(store, "TLSTest")).toMatchObject({
          insecure: true,
          cnsa2: false,
        }),
      );
    });

    it("should save TLS (CNSA 2.0) as TLS with cnsa2", async () => {
      mocks.engine = "tauri";
      mocks.tlsProxy = TLS_PROXY;
      onTestFinished(() => {
        mocks.engine = "web";
        mocks.tlsProxy = undefined;
      });
      const { store } = await openConnect([]);
      fillConnectForm("TLSTest", "localhost", "9092");
      await pickSecurity("TLS", "TLS (CNSA 2.0)");
      fireEvent.click(findButton("Connect"));
      await waitFor(() =>
        expect(savedCore(store, "TLSTest")).toMatchObject({
          insecure: false,
          cnsa2: true,
        }),
      );
    });

    it("should rename the edited Core in place and preserve its login", async () => {
      const alpha = createCore("Alpha", {
        username: "user_u",
        password: "pass_p",
        lastLogin: 1234,
      });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha], alpha.key),
      );
      fireEvent.change(connectNameInput(), { target: { value: "Alpha_Edited" } });
      fireEvent.click(findButton("Save"));
      await waitFor(() => {
        const edited = Session.Core.selectState(store.getState(), alpha.key);
        expect(edited?.name).toEqual("Alpha_Edited");
        // The address did not change, so neither did the key it implies.
        expect(edited?.key).toEqual(alpha.key);
        expect(edited?.username).toEqual("user_u");
        expect(edited?.password).toEqual("pass_p");
        // a new lastLogin would give the Core a new client
        expect(edited?.lastLogin).toEqual(1234);
      });
      await waitFor(() => expect(screen.queryByLabelText(/^Name/)).toBeNull());
    });

    it("should keep a redeemed token when the address stays", async () => {
      const alpha = createCore("Alpha", { token: "sys_invited", lastLogin: 1 });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha], alpha.key),
      );
      fireEvent.change(connectNameInput(), { target: { value: "Alpha_Edited" } });
      fireEvent.click(findButton("Save"));
      await waitFor(() => {
        const edited = Session.Core.selectState(store.getState(), alpha.key);
        expect(edited?.name).toEqual("Alpha_Edited");
        expect(edited?.token).toEqual("sys_invited");
        expect(edited?.lastLogin).toEqual(1);
      });
    });

    it("should drop a redeemed token when the address moves", async () => {
      const alpha = createCore("Alpha", { token: "sys_invited" });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha], alpha.key),
      );
      fireEvent.change(connectHostInput(), {
        target: { value: "elsewhere.example.com" },
      });
      fireEvent.click(findButton("Save"));
      await waitFor(() => {
        const edited = Session.Core.selectState(store.getState(), alpha.key);
        expect(edited?.host).toEqual("elsewhere.example.com");
        expect(edited?.token).toBeUndefined();
      });
    });

    it("should keep the CNSA 2.0 setting of the edited Core", async () => {
      const alpha = createCore("Alpha", { insecure: false, cnsa2: true });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha], alpha.key),
      );
      fireEvent.change(connectNameInput(), { target: { value: "Alpha_Edited" } });
      fireEvent.click(findButton("Save"));
      await waitFor(() =>
        expect(Session.Core.selectState(store.getState(), alpha.key)).toMatchObject({
          name: "Alpha_Edited",
          cnsa2: true,
        }),
      );
    });

    it("should keep the accepted certificate of a Core that moves", async () => {
      const alpha = createCore("Alpha", { insecure: false, ca: CA });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha], alpha.key),
      );
      const code = screen.getByText(installation.certificateCode(CA));
      expect(treatment(code)).toBe("prose");
      fireEvent.change(connectHostInput(), { target: { value: "moved.lan" } });
      fireEvent.click(findButton("Save"));
      await waitFor(() =>
        expect(Session.Core.selectState(store.getState(), alpha.key)).toMatchObject({
          host: "moved.lan",
          ca: CA,
        }),
      );
    });

    it("should forget the accepted certificate only on a save", async () => {
      const alpha = createCore("Alpha", { insecure: false, ca: CA });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha], alpha.key),
      );
      fireEvent.click(findButton("Forget"));
      await waitFor(() =>
        expect(screen.queryByText(installation.certificateCode(CA))).toBeNull(),
      );
      const saved = (): Session.Core.Core | undefined =>
        Session.Core.selectState(store.getState(), alpha.key);
      expect(saved()?.ca).toBe(CA);
      fireEvent.click(findButton("Save"));
      await waitFor(() => expect(saved()?.ca).toBeUndefined());
    });

    it("should drop the accepted certificate of a Core set to no TLS", async () => {
      const alpha = createCore("Alpha", { insecure: false, ca: CA });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha], alpha.key),
      );
      await pickSecurity("TLS", "None");
      expect(screen.queryByText(installation.certificateCode(CA))).toBeNull();
      fireEvent.click(findButton("Save"));
      await waitFor(() => {
        const saved = Session.Core.selectState(store.getState(), alpha.key);
        expect(saved?.insecure).toBe(true);
        expect(saved?.ca).toBeUndefined();
      });
    });

    it("should save the Security that the user picks for an edited Core", async () => {
      mocks.tlsProxy = TLS_PROXY;
      onTestFinished(() => {
        mocks.tlsProxy = undefined;
      });
      const alpha = createCore("Alpha", { insecure: false, cnsa2: true });
      const { store } = await openConnect(
        [{ coreKey: alpha.key }],
        createCoreState([alpha], alpha.key),
      );
      await pickSecurity("TLS (CNSA 2.0)", "TLS");
      fireEvent.click(findButton("Save"));
      await waitFor(() =>
        expect(Session.Core.selectState(store.getState(), alpha.key)).toMatchObject({
          insecure: false,
          cnsa2: false,
        }),
      );
    });
  });
});
