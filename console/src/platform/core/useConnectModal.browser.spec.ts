// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Core } from "@/platform/core";
import {
  connectHostInput,
  connectNameInput,
  fillConnectForm,
} from "@/platform/core/testutil";
import {
  findButton,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import { type ConsolePreloadedState, getBySelector } from "@/testutil";

const mocks = vi.hoisted((): { engine: "web" | "tauri"; coreSelectable: boolean } => ({
  engine: "web",
  coreSelectable: true,
}));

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

// The form asks whether the Core uses TLS, so the box is checked for insecure false.
const secureBox = (): HTMLInputElement =>
  getBySelector<HTMLInputElement>(document.body, ".lyra-field__secure input");

const cnsa2Box = (): HTMLInputElement | null =>
  document.body.querySelector<HTMLInputElement>(".lyra-field__cnsa2 input");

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
      [false, true],
      [true, false],
    ])("should check Secure for insecure %s: %s", async (insecure, checked) => {
      const alpha = createCore("Alpha", { insecure });
      await openConnect([{ coreKey: alpha.key }], createCoreState([alpha]));
      expect(secureBox().checked).toBe(checked);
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

  describe("CNSA 2.0", () => {
    afterEach(() => {
      mocks.engine = "web";
    });

    it("should not offer CNSA 2.0 in a browser", async () => {
      await openConnect([]);
      if (!secureBox().checked) fireEvent.click(secureBox());
      expect(cnsa2Box()).toBeNull();
    });

    it("should offer CNSA 2.0 on desktop only for a secure Core", async () => {
      mocks.engine = "tauri";
      await openConnect([]);
      if (secureBox().checked) fireEvent.click(secureBox());
      await waitFor(() => expect(cnsa2Box()).toBeNull());
      fireEvent.click(secureBox());
      await waitFor(() => expect(cnsa2Box()).not.toBeNull());
    });

    it("should save CNSA 2.0 for a secure Core", async () => {
      mocks.engine = "tauri";
      const { store } = await openConnect([]);
      fillConnectForm("CNSA", "localhost", "9093");
      if (!secureBox().checked) fireEvent.click(secureBox());
      await waitFor(() => expect(cnsa2Box()).not.toBeNull());
      fireEvent.click(cnsa2Box() as HTMLInputElement);
      fireEvent.click(findButton("Connect"));
      await waitFor(() => {
        const created = Object.values(
          store.getState()[Session.Core.SLICE_NAME].cores,
        ).find((c) => c.name === "CNSA");
        expect(created?.cnsa2).toBe(true);
      });
    });

    it("should check CNSA 2.0 for an edited CNSA 2.0 Core", async () => {
      mocks.engine = "tauri";
      const alpha = createCore("Alpha", { insecure: false, cnsa2: true });
      await openConnect([{ coreKey: alpha.key }], createCoreState([alpha]));
      await waitFor(() => expect(cnsa2Box()?.checked).toBe(true));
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

    it.each([
      [true, false],
      [false, true],
    ])("should save Secure %s as insecure %s", async (secure, insecure) => {
      const { store } = await openConnect([]);
      fillConnectForm("TLSTest", "localhost", "9092");
      if (secureBox().checked !== secure) fireEvent.click(secureBox());
      fireEvent.click(findButton("Connect"));
      await waitFor(() => {
        const created = Object.values(
          store.getState()[Session.Core.SLICE_NAME].cores,
        ).find((c) => c.name === "TLSTest");
        expect(created?.insecure).toBe(insecure);
      });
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
  });
});
