// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type connection, license, type Synnax } from "@synnaxlabs/client";
import { spyOnSend } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";

import { Guard } from "@/feature/license/Guard";
import type { Portal } from "@/platform/portal";
import { renderWithStatus, type StatusHarness } from "@/testutil";

export const GUARDED_CONTENT = "licensed content";

/** Matches the handoff code that the Console puts in a portal link. */
export const HANDOFF_CODE = /^[0-9a-f-]{36}$/;

/**
 * Renders a {@link Guard} over {@link GUARDED_CONTENT} with the given client,
 * connection status, and portal. The client stays unconnected, because an unlicensed
 * Core never settles a connection.
 */
export const renderGuard = async (
  client: Synnax | null,
  status?: connection.Status,
  portal?: Portal.Client,
): Promise<StatusHarness> =>
  await renderWithStatus(
    <Guard>
      <span>{GUARDED_CONTENT}</span>
    </Guard>,
    { client, status, portal },
  );

/** Finds the button labeled `label` that opens the portal, and returns its link. */
export const findPortalLink = async (label: string): Promise<string> => {
  const link = (await screen.findByText(label)).closest("a");
  if (link == null) throw new Error(`${label} is not a link`);
  return link.href;
};

/**
 * Answers each read of the license with info, in place of the license of the test Core.
 * Other requests go to the Core.
 */
export const stubLicense = (
  client: Synnax,
  info: license.Info,
  field: "transport" = "transport",
): void => {
  const { unary } = client[field];
  const send = unary.send.bind(unary);
  spyOnSend(client).mockImplementation(async (...args) => {
    if (args[0] === license.RETRIEVE_ENDPOINT) return info;
    return await send(...args);
  });
};
