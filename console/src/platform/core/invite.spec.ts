// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFinished } from "vitest";

import { Core } from "@/platform/core";
import { Session } from "@/session";

const ADDRESS = { host: "core.example.com", port: 9090, insecure: false };
const CODE = "syi_abc-DEF_123";

const open = (url: string): void => {
  window.history.replaceState(null, "", url);
  onTestFinished(() => window.history.replaceState(null, "", "/"));
};

describe("invite links", () => {
  it.each(["localhost", "app.localhost", "127.0.0.1", "127.4.3.2", "::1", "[::1]"])(
    "should find that %s is a loopback address",
    (host) => expect(Core.isLoopback(host)).toBe(true),
  );

  it.each(["core.example.com", "10.0.0.4", "localhost.example.com", "1270.0.0.1"])(
    "should find that %s is not a loopback address",
    (host) => expect(Core.isLoopback(host)).toBe(false),
  );

  it("should put the code in the fragment of the Core's own page", () => {
    const link = Core.createInviteLink(ADDRESS, CODE);
    expect(link).toBe(`https://core.example.com:9090/#invite=${CODE}`);
    const url = new URL(link);
    expect(url.pathname + url.search).not.toContain(CODE);
    open(`/${url.hash}`);
    expect(Core.takeBrowserInvite()?.code).toBe(CODE);
  });

  it("should put an IPv6 host in brackets", () => {
    const link = Core.createInviteLink({ ...ADDRESS, host: "::1" }, CODE);
    expect(new URL(link).hostname).toBe("[::1]");
  });

  it("should read the Core's address and the code from a desktop link", () => {
    expect(
      Core.parseDesktopInvite(
        `${Core.DESKTOP_INVITE_PREFIX}?host=core.example.com&port=9090#invite=${CODE}`,
      ),
    ).toEqual({ ...ADDRESS, code: CODE });
  });

  it("should read an insecure Core from a desktop link", () => {
    expect(
      Core.parseDesktopInvite(
        `${Core.DESKTOP_INVITE_PREFIX}?host=a&port=1&insecure=true#invite=${CODE}`,
      ).insecure,
    ).toBe(true);
  });

  it("should take no code from a fragment with a blank one", () => {
    open("/#invite=%20");
    expect(Core.takeBrowserInvite()).toBeNull();
  });

  it("should refuse a desktop link without a code", () => {
    expect(() =>
      Core.parseDesktopInvite("synnax://invite?host=core.example.com&port=9090"),
    ).toThrow("The invite link has no invite code.");
  });

  it("should refuse a desktop link without an address", () => {
    expect(() =>
      Core.parseDesktopInvite(`synnax://invite?port=9090#invite=${CODE}`),
    ).toThrow("The invite link has no Core address.");
    expect(() =>
      Core.parseDesktopInvite(`synnax://invite?host=a&port=x#invite=${CODE}`),
    ).toThrow("The invite link has no Core address.");
  });

  describe("takeBrowserInvite", () => {
    it("should take the code for the serving Core and clear the fragment", () => {
      open(`/?keep=1#invite=${CODE}`);
      expect(Core.takeBrowserInvite()).toEqual({
        core: Session.Core.SERVED_KEY,
        code: CODE,
      });
      expect(window.location.hash).toBe("");
      expect(window.location.search).toBe("?keep=1");
    });

    it("should leave an address without a code alone", () => {
      open("/?keep=1#other=1");
      expect(Core.takeBrowserInvite()).toBeNull();
      expect(window.location.hash).toBe("#other=1");
    });
  });
});
