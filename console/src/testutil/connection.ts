// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, license, MissingLicenseError } from "@synnaxlabs/client";
import { expect, type MockInstance, onTestFinished, vi } from "vitest";

/** The base URL of a TLS proxy for specs. Nothing listens on its port. */
export const TLS_PROXY = "http://127.0.0.1:9/secret";

/** Why a TLS proxy for specs did not start. */
export const TLS_PROXY_ERROR = {
  kind: "no_certificate",
  path: "/etc/ca.der",
  variable: "SYNNAX_CLIENT_CA_CERT",
} as const;

/** The description of the status for {@link TLS_PROXY_ERROR}. */
export const TLS_PROXY_DESCRIPTION =
  "The Console's CNSA 2.0 proxy did not start. The CA file `/etc/ca.der`, which " +
  "`SYNNAX_CLIENT_CA_CERT` names, holds no PEM certificate. Restart the Console after " +
  "you fix it.";

/** The text of {@link TLS_PROXY_DESCRIPTION} on the screen. */
export const TLS_PROXY_REASON = TLS_PROXY_DESCRIPTION.replaceAll("`", "");

/**
 * Asserts that element holds the reason for {@link TLS_PROXY_ERROR} and shows its path
 * and variable as code.
 */
export const expectProxyReason = (element: HTMLElement): void => {
  expect(element.textContent).toContain(TLS_PROXY_REASON);
  const code = Array.from(element.querySelectorAll("code"), (c) => c.textContent);
  expect(code).toEqual([TLS_PROXY_ERROR.path, TLS_PROXY_ERROR.variable]);
};

/** Returns the URL of each call of a spy on fetch. */
export const fetchURLsOf = (spy: MockInstance<typeof fetch>): string[] =>
  spy.mock.calls.map(([input]) =>
    input instanceof Request ? input.url : input.toString(),
  );

/**
 * Records the URL of each fetch and lets the fetch run. Restores fetch when the test
 * finishes.
 * @returns a function that gives the URLs so far.
 */
export const captureFetchURLs = (): (() => string[]) => {
  const spy = vi.spyOn(globalThis, "fetch");
  onTestFinished(() => spy.mockRestore());
  return () => fetchURLsOf(spy);
};

/** A Core that the Console reached before and cannot reach now. */
export const UNREACHABLE_STATUS: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "error",
  message: "Cannot reach Core",
  details: {
    ...connection.DEFAULT_STATUS.details,
    authenticated: true,
    reason: "unreachable",
  },
};

export const UNLICENSED_STATUS: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "error",
  message: license.STATE_MESSAGES.missing,
  details: {
    ...connection.DEFAULT_STATUS.details,
    authenticated: true,
    reason: "unlicensed",
    error: new MissingLicenseError(license.STATE_MESSAGES.missing),
  },
};

/** An unlicensed Core 0.60.1, as a check from a client 0.61.0 reports it. */
export const INCOMPATIBLE_UNLICENSED_STATUS: connection.Status = {
  ...UNLICENSED_STATUS,
  details: {
    ...UNLICENSED_STATUS.details,
    clientVersion: "0.61.0",
    nodeVersion: "0.60.1",
    clientServerCompatible: false,
  },
};
