// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type ConnectionParams,
  detectConnection,
} from "@/platform/core/detectConnection";
import type { Session } from "@/session";

type Address = Pick<ConnectionParams, "host" | "port" | "insecure">;

const FRAGMENT_KEY = "invite";

const fragment = (code: string): string =>
  `#${new URLSearchParams({ [FRAGMENT_KEY]: code }).toString()}`;

// an IPv6 address needs brackets before its port
const urlHost = (host: string): string =>
  host.includes(":") && !host.startsWith("[") ? `[${host}]` : host;

/** Reports whether host is a loopback address, which reaches no other computer. */
export const isLoopback = (host: string): boolean => {
  const bare = host.replace(/^\[|\]$/g, "").toLowerCase();
  return (
    bare === "localhost" ||
    bare.endsWith(".localhost") ||
    bare === "::1" ||
    /^127(\.\d{1,3}){3}$/.test(bare)
  );
};

/**
 * Returns the link that opens the web Console the Core serves, with the invite code
 * filled in. The code is in the fragment, which a browser never sends to a server.
 */
export const createInviteLink = (
  { host, port, insecure }: Address,
  code: string,
): string =>
  `${insecure ? "http" : "https"}://${urlHost(host)}:${port}/${fragment(code)}`;

const parseInviteFragment = (hash: string): string | undefined => {
  const code = new URLSearchParams(hash.replace(/^#/, "")).get(FRAGMENT_KEY)?.trim();
  return code == null || code === "" ? undefined : code;
};

/**
 * Takes the invite code from the URL fragment of a page that a Core serves, and removes
 * the fragment from the address bar and the history entry. Call it once, before the
 * Console renders.
 * @returns the invite for the serving Core, or null when the page holds none.
 */
export const takeBrowserInvite = (): Session.Link.Invite | null => {
  const code = parseInviteFragment(window.location.hash);
  if (code == null) return null;
  const { pathname, search } = window.location;
  window.history.replaceState(window.history.state, "", `${pathname}${search}`);
  const core = detectConnection();
  return core == null ? null : { core: core.key, code };
};
