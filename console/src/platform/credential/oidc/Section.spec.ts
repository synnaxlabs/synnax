// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type access,
  AccountLinkedError,
  type auth,
  connection,
  type resource,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestClientWithRole,
  createTestUser,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { clearMocks, mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createElement, type FC, type PropsWithChildren } from "react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

const runtime = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "web" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, runtime);
});

import { Core } from "@/platform/core";
import {
  createHold,
  LOCAL_SUBJECT,
  type LocalInvite,
  type OIDCServer,
  pointAtOIDC,
  serveOIDC,
  type ServeOIDCParams,
} from "@/platform/core/server/testutil";
import { OIDC_SECRETS } from "@/platform/core/testutil";
import { OIDC } from "@/platform/credential/oidc";
import { findButton } from "@/platform/modals/testutil";
import { Session } from "@/session";
import { createCore } from "@/session/core/testutil";
import {
  CaptureStatuses,
  createConsoleWrapper,
  createStatusConsoleWrapper,
  disableActEnvironment,
  getIconButtons,
} from "@/testutil";

// the local auth server answers outside any act
disableActEnvironment();

const PROVIDER: auth.OIDCLogin = {
  provider: "company-sso",
  issuer: "https://sso.example.com",
  authorizationEndpoint: "https://sso.example.com/authorize",
  clientId: "synnax",
};

const OTHER_PROVIDER: auth.OIDCLogin = {
  ...PROVIDER,
  provider: "other-sso",
  issuer: "https://other.example.com",
};

const createLink = (subject: resource.ID): auth.oidc.Link => ({
  key: crypto.randomUUID(),
  user: subject.key,
  issuer: PROVIDER.issuer,
  account: "1234567890",
  label: "ada@example.com",
});

const CORE = createCore("local");

const createInvite = (subject: resource.ID): LocalInvite => ({
  key: crypto.randomUUID(),
  user: subject.key,
  expiry: 1,
});

const OTHER_USER = user.resourceID("9f8e7d6c-5b4a-4392-8170-6f5e4d3c2b1a");

// A client of a local server that has opened its session, so it knows its subject.
const open = async (params?: ServeOIDCParams) => {
  const server = await serveOIDC(params);
  const client = createTestClient(server.address);
  await client.auth.oidc.retrieve();
  return { client, server };
};

// The modal around the section needs a browser, which cannot start a local server.
const renderSection = (
  wrapper: FC<PropsWithChildren>,
  subject: resource.ID,
  onStatuses?: (statuses: Status.NotificationSpec[]) => void,
) => {
  const onMessage = vi.fn<(message: string | null) => void>();
  render(
    createElement(
      wrapper,
      null,
      createElement(OIDC.Section, { subject, onMessage }),
      createElement(OIDC.Invite, { subject, onMessage }),
      onStatuses != null && createElement(CaptureStatuses, { onStatuses }),
    ),
  );
  return onMessage;
};

const renderLocal = async (
  client: Synnax,
  subject: resource.ID,
  onStatuses?: (statuses: Status.NotificationSpec[]) => void,
  core: Session.Core.Core = CORE,
) => {
  // a local server cannot hold the streams a connected client opens
  const { wrapper } = await createStatusConsoleWrapper({
    client,
    status: connection.DEFAULT_STATUS,
    preloadedState: {
      [Session.Core.SLICE_NAME]: {
        ...Session.Core.ZERO_SLICE_STATE,
        cores: { [core.key]: core },
        selected: core.key,
      },
    },
  });
  return renderSection(wrapper, subject, onStatuses);
};

describe("OIDC section", () => {
  // jsdom serves no secure context; a provider link needs one
  const setSecureContext = (secure: boolean) =>
    Object.defineProperty(window, "isSecureContext", {
      value: secure,
      configurable: true,
    });

  beforeEach(() => setSecureContext(true));

  afterEach(() => {
    setSecureContext(false);
    runtime.engine = "web";
  });

  it("should list the links and offer the providers left to link", async () => {
    const { client } = await open({
      providers: [PROVIDER, OTHER_PROVIDER],
      links: [createLink(LOCAL_SUBJECT)],
    });
    await renderLocal(client, LOCAL_SUBJECT);
    await screen.findByText("ada@example.com");
    await screen.findByText(PROVIDER.provider);
    await screen.findByText(`Link ${OTHER_PROVIDER.provider}`);
    expect(screen.queryByText(`Link ${PROVIDER.provider}`)).toBeNull();
  });

  it("should draw each provider's logo in brand color", async () => {
    const gitlab: auth.OIDCLogin = {
      provider: "GitLab",
      issuer: "https://gitlab.com",
      authorizationEndpoint: "https://gitlab.com/oauth/authorize",
      clientId: "synnax",
    };
    const microsoft: auth.OIDCLogin = {
      provider: "Microsoft",
      issuer: "https://login.microsoftonline.com",
      authorizationEndpoint: "https://login.microsoftonline.com/acme/authorize",
      clientId: "synnax",
    };
    const { client } = await open({
      providers: [gitlab, microsoft],
      links: [{ ...createLink(LOCAL_SUBJECT), issuer: microsoft.issuer }],
    });
    await renderLocal(client, LOCAL_SUBJECT);
    const link = await screen.findByRole("button", { name: "Link GitLab" });
    expect(link.querySelector("svg")?.style.color).toEqual("rgb(226, 67, 41)");
    const row = (await screen.findByText("Microsoft")).closest("div");
    const parts = Array.from(row?.querySelectorAll<SVGGElement>("svg g") ?? []);
    expect(parts.map((part) => part.style.color)).toEqual([
      "rgb(242, 80, 34)",
      "rgb(127, 186, 0)",
      "rgb(0, 164, 239)",
      "rgb(255, 185, 0)",
    ]);
  });

  it("should name an account without a label by its ID", async () => {
    const { client } = await open({
      links: [{ ...createLink(LOCAL_SUBJECT), label: "" }],
    });
    await renderLocal(client, LOCAL_SUBJECT);
    expect(await screen.findByText("1234567890")).toBeTruthy();
  });

  it("should offer to unlink the caller's own account", async () => {
    const { client } = await open({ links: [createLink(LOCAL_SUBJECT)] });
    await renderLocal(client, LOCAL_SUBJECT);
    await screen.findByText("ada@example.com");
    expect(getIconButtons(document.body, "delete")).toHaveLength(1);
  });

  it("should mark a browser Link as a link for the Core it started on", async () => {
    const { client } = await open({ providers: [PROVIDER] });
    await renderLocal(client, LOCAL_SUBJECT);
    fireEvent.click(await screen.findByText(`Link ${PROVIDER.provider}`));
    onTestFinished(() => sessionStorage.clear());
    await waitFor(() =>
      expect(
        JSON.parse(sessionStorage.getItem("synnax-oidc-login") ?? "{}"),
      ).toMatchObject({ purpose: "link", core: CORE.key }),
    );
  });

  it("should offer no Link on another user", async () => {
    const { client } = await open({
      providers: [PROVIDER, OTHER_PROVIDER],
      links: [createLink(OTHER_USER)],
    });
    await renderLocal(client, OTHER_USER);
    await screen.findByText("ada@example.com");
    await screen.findByText(PROVIDER.provider);
    await expectAlways(() =>
      expect(screen.queryByText(`Link ${OTHER_PROVIDER.provider}`)).toBeNull(),
    );
  });

  it("should report a failed read of the providers", async () => {
    const { client } = await open({ methodsFailed: true });
    let statuses: Status.NotificationSpec[] = [];
    await renderLocal(client, LOCAL_SUBJECT, (s) => (statuses = s));
    await waitFor(() =>
      expect(statuses.map((s) => s.message)).toContain(
        "Failed to retrieve the login providers",
      ),
    );
  });

  describe("invites", () => {
    const CREATE = "Create invite";
    const REPLACE = "Replace invite";
    const ALL: access.Action[] = ["create", "update", "delete"];

    it.each([
      ["another user", OTHER_USER],
      ["the caller", LOCAL_SUBJECT],
    ])("should hide without permission to change invites of %s", async (_, subject) => {
      const { client, server } = await open({ userActions: ["retrieve"] });
      await renderLocal(client, subject);
      await screen.findByText("Provider accounts");
      await waitFor(() => expect(server.policyReads).toBeGreaterThan(0));
      await expectAlways(() => expect(screen.queryByText(CREATE)).toBeNull());
    });

    it("should show a new invite's code until the section unmounts", async () => {
      const { client, server } = await open({ userActions: ALL });
      const onMessage = await renderLocal(client, OTHER_USER);
      fireEvent.click(await screen.findByText(CREATE));
      await waitFor(() => expect(server.invites).toHaveLength(1));
      const token = `syi_${server.invites[0].key}`;
      expect(await screen.findByText(token)).toBeTruthy();
      expect(
        screen.getByText("Copy this invite code now. You won't see it again."),
      ).toBeTruthy();
      await waitFor(() =>
        expect(onMessage).toHaveBeenLastCalledWith("Successfully created invite"),
      );
      cleanup();
      await renderLocal(client, OTHER_USER);
      await screen.findByText(REPLACE);
      expect(screen.queryByText(token)).toBeNull();
    });

    it("should copy a link or the code of a new invite", async () => {
      const writeText = stubClipboardWriteText();
      const { client, server } = await open({ userActions: ALL });
      const remote = createCore("remote", {
        host: "core.example.com",
        insecure: false,
      });
      await renderLocal(client, OTHER_USER, undefined, remote);
      fireEvent.click(await screen.findByText(CREATE));
      await waitFor(() => expect(server.invites).toHaveLength(1));
      const token = `syi_${server.invites[0].key}`;
      fireEvent.click(await screen.findByText("Copy invite link"));
      await waitFor(() =>
        expect(writeText).toHaveBeenCalledWith(Core.createInviteLink(remote, token)),
      );
      expect(screen.queryByText(token)).toBeNull();
      fireEvent.click(screen.getByText("Copy code"));
      await waitFor(() => expect(writeText).toHaveBeenLastCalledWith(token));
    });

    // 0.0.0.0 reaches the local server but is not a loopback address.
    it("should offer a link to a Core without TLS that accepts passwords", async () => {
      const writeText = stubClipboardWriteText();
      const { client, server } = await open({ userActions: ALL });
      const remote = createCore("remote", { ...server.address, host: "0.0.0.0" });
      await renderLocal(client, OTHER_USER, undefined, remote);
      fireEvent.click(await screen.findByText(CREATE));
      await waitFor(() => expect(server.invites).toHaveLength(1));
      const token = `syi_${server.invites[0].key}`;
      fireEvent.click(await screen.findByText("Copy invite link"));
      await waitFor(() =>
        expect(writeText).toHaveBeenCalledWith(Core.createInviteLink(remote, token)),
      );
    });

    it("should offer no link to a Core without TLS or passwords", async () => {
      const { client, server } = await open({ userActions: ALL, methods: ["oidc"] });
      const remote = createCore("remote", { ...server.address, host: "0.0.0.0" });
      await renderLocal(client, OTHER_USER, undefined, remote);
      fireEvent.click(await screen.findByText(CREATE));
      await waitFor(() => expect(server.invites).toHaveLength(1));
      expect(
        await screen.findByText(
          "A link needs a Core with TLS or password login, so share the code.",
        ),
      ).toBeTruthy();
      expect(screen.getByText(`syi_${server.invites[0].key}`)).toBeTruthy();
      expect(screen.queryByText("Copy invite link")).toBeNull();
    });

    it("should offer no link to a CNSA 2.0 Core", async () => {
      const { client, server } = await open({ userActions: ALL });
      const remote = createCore("remote", {
        host: "core.example.com",
        insecure: false,
        cnsa2: true,
      });
      await renderLocal(client, OTHER_USER, undefined, remote);
      fireEvent.click(await screen.findByText(CREATE));
      await waitFor(() => expect(server.invites).toHaveLength(1));
      expect(
        await screen.findByText(
          "A browser can't reach a CNSA 2.0 Core, so share the code.",
        ),
      ).toBeTruthy();
      expect(screen.getByText(`syi_${server.invites[0].key}`)).toBeTruthy();
      expect(screen.queryByText("Copy invite link")).toBeNull();
    });

    it("should offer no link to a Core at a loopback address", async () => {
      const { client, server } = await open({ userActions: ALL });
      await renderLocal(client, OTHER_USER);
      fireEvent.click(await screen.findByText(CREATE));
      await waitFor(() => expect(server.invites).toHaveLength(1));
      expect(
        await screen.findByText(
          "This Core's address works only on this computer, so share the code.",
        ),
      ).toBeTruthy();
      expect(screen.getByText(`syi_${server.invites[0].key}`)).toBeTruthy();
      expect(screen.queryByText("Copy invite link")).toBeNull();
    });

    it("should revoke a live invite and hide its code", async () => {
      const old = createInvite(OTHER_USER);
      const { client, server } = await open({
        userActions: ALL,
        invites: [old],
      });
      const onMessage = await renderLocal(client, OTHER_USER);
      expect(await screen.findByText(/^Invite expires/)).toBeTruthy();
      fireEvent.click(await screen.findByText(REPLACE));
      await waitFor(() => expect(server.invites[0].key).not.toBe(old.key));
      const token = `syi_${server.invites[0].key}`;
      await screen.findByText(token);
      fireEvent.click(await screen.findByText("Revoke"));
      await screen.findByText(CREATE);
      expect(server.invites).toEqual([]);
      expect(screen.queryByText(/^Invite expires/)).toBeNull();
      expect(screen.queryByText(token)).toBeNull();
      await waitFor(() =>
        expect(onMessage).toHaveBeenLastCalledWith("Successfully revoked invite"),
      );
    });

    it("should say that a new invite replaces a live one", async () => {
      const old = createInvite(OTHER_USER);
      const { client, server } = await open({
        userActions: ALL,
        invites: [old],
      });
      await renderLocal(client, OTHER_USER);
      fireEvent.click(await screen.findByText(REPLACE));
      expect(screen.queryByText(CREATE)).toBeNull();
      await waitFor(() => expect(server.invites[0].key).not.toBe(old.key));
      expect(server.invites).toHaveLength(1);
    });

    it("should offer no new invite without create permission", async () => {
      const { client, server } = await open({ userActions: ["update"] });
      await renderLocal(client, OTHER_USER);
      await screen.findByText("Provider accounts");
      await waitFor(() => expect(server.policyReads).toBeGreaterThan(0));
      await expectAlways(() => expect(screen.queryByText(CREATE)).toBeNull());
    });

    it("should replace but not revoke an invite without delete permission", async () => {
      const { client, server } = await open({
        userActions: ["update"],
        invites: [createInvite(OTHER_USER)],
      });
      await renderLocal(client, OTHER_USER);
      await screen.findByText(REPLACE);
      await waitFor(() => expect(server.policyReads).toBeGreaterThan(0));
      expect(screen.queryByText("Revoke")).toBeNull();
    });

    // an expired invite stays stored, so a new one may be an update on the Core
    it("should offer no new invite with create permission alone", async () => {
      const { client, server } = await open({ userActions: ["create"] });
      await renderLocal(client, OTHER_USER);
      await screen.findByText("Provider accounts");
      await waitFor(() => expect(server.policyReads).toBeGreaterThan(0));
      await expectAlways(() => expect(screen.queryByText(CREATE)).toBeNull());
    });

    it("should create a new invite with create and update permission", async () => {
      const { client, server } = await open({ userActions: ["create", "update"] });
      await renderLocal(client, OTHER_USER);
      fireEvent.click(await screen.findByText(CREATE));
      await waitFor(() => expect(server.invites).toHaveLength(1));
      await screen.findByText(/^Invite expires/);
      expect(screen.getByText(REPLACE)).toBeTruthy();
      expect(screen.queryByText("Revoke")).toBeNull();
    });

    it.each([
      ["Revoke", REPLACE, "Successfully revoked invite"],
      [REPLACE, "Revoke", "Successfully created invite"],
    ])("should keep %s from running with %s", async (first, second, done) => {
      const hold = createHold("/auth/oidc/invite/create", "/auth/oidc/invite/delete");
      const { client, server } = await open({
        userActions: ALL,
        invites: [createInvite(OTHER_USER)],
        hold,
      });
      const onMessage = await renderLocal(client, OTHER_USER);
      await screen.findByText(/^Invite expires/);
      fireEvent.click(await screen.findByText(first));
      await waitFor(() => expect(server.held).toBe(1));
      fireEvent.click(screen.getByText(second));
      await expectAlways(() => expect(server.held).toBe(1));
      hold.release();
      await waitFor(() => expect(onMessage).toHaveBeenLastCalledWith(done));
    });
  });

  describe("with a Core's permissions", () => {
    const openOther = async (client: Synnax) => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const { user: other } = await createTestUser(owner, { role });
      const subject = user.resourceID(other.key);
      const server = await serveOIDC({ links: [createLink(subject)] });
      pointAtOIDC(client, server);
      const { wrapper } = await createConsoleWrapper({ client });
      renderSection(wrapper, subject);
      await screen.findByText("ada@example.com");
      return server;
    };

    // the unlink confirm needs a browser; useModal.browser.spec runs it
    it("should offer to unlink another user's account with delete permission", async () => {
      await openOther(createTestClient());
      await waitFor(() =>
        expect(getIconButtons(document.body, "delete")).toHaveLength(1),
      );
    });

    it("should offer no unlink without delete permission", async () => {
      const viewer = await createTestClientWithRole(createTestClient(), "Viewer");
      await openOther(viewer);
      await expectAlways(() =>
        expect(getIconButtons(document.body, "delete")).toHaveLength(0),
      );
    });
  });

  describe("on desktop", () => {
    // the query the provider redirects to the loopback port with
    let redirect = "code=abc";

    beforeEach(() => {
      redirect = "code=abc";
      runtime.engine = "tauri";
      mockWindows("main");
      mockIPC((cmd, args) => {
        if (cmd === "oidc_secrets") return OIDC_SECRETS;
        if (cmd === "oidc_listen") return 4242;
        if (cmd === "oidc_wait")
          return `${redirect}&state=${(args as { state: string }).state}`;
        return undefined;
      });
      onTestFinished(clearMocks);
    });

    const clickLink = async (server: OIDCServer, client: Synnax) => {
      let statuses: Status.NotificationSpec[] = [];
      const onMessage = await renderLocal(client, LOCAL_SUBJECT, (s) => (statuses = s));
      await screen.findByText(`Link ${PROVIDER.provider}`);
      fireEvent.click(findButton(`Link ${PROVIDER.provider}`));
      await waitFor(() => expect(server.linked).toHaveLength(1));
      return {
        onMessage,
        messages: () => statuses.map((s) => s.message),
        failed: () => statuses.find((s) => s.message === "Failed to link account"),
      };
    };

    it("should link the account over the loopback redirect", async () => {
      const { client, server } = await open({ providers: [PROVIDER] });
      const { onMessage } = await clickLink(server, client);
      await screen.findByText("ada@example.com");
      expect(server.linked[0]).toMatchObject({
        provider: PROVIDER.provider,
        code: "abc",
        redirect_uri: "http://127.0.0.1:4242/callback",
      });
      expect(onMessage).toHaveBeenLastCalledWith("Successfully linked account");
    });

    it("should report a cancelled link as information", async () => {
      redirect = "error=access_denied";
      const { client, server } = await open({ providers: [PROVIDER] });
      let statuses: Status.NotificationSpec[] = [];
      await renderLocal(client, LOCAL_SUBJECT, (s) => (statuses = s));
      await screen.findByText(`Link ${PROVIDER.provider}`);
      fireEvent.click(findButton(`Link ${PROVIDER.provider}`));
      await waitFor(() =>
        expect(statuses).toContainEqual(
          expect.objectContaining({ variant: "info", message: "Link not finished" }),
        ),
      );
      expect(statuses.map((s) => s.variant)).not.toContain("error");
      expect(server.linked).toHaveLength(0);
    });

    it("should report a link the Core refuses", async () => {
      const { client, server } = await open({
        providers: [PROVIDER],
        linkRefusal: "sy.validation",
      });
      const { messages } = await clickLink(server, client);
      await waitFor(() => expect(messages()).toContain("Failed to link account"));
    });

    it("should name the provider of an account another user holds", async () => {
      const { client, server } = await open({
        providers: [PROVIDER],
        linkRefusal: AccountLinkedError.TYPE,
      });
      const { failed } = await clickLink(server, client);
      await waitFor(() =>
        expect(failed()).toMatchObject({
          description: `This ${PROVIDER.provider} account is linked to another user.`,
        }),
      );
    });
  });
});
