// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, status, Synnax } from "@synnaxlabs/client";
import { waitForStreamLive } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { Timestamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen } from "@testing-library/react";
import type { ReactElement } from "react";

import { Notifications } from "@/platform/notifications";
import { Panel } from "@/platform/panel";
import { createConsoleWrapper } from "@/testutil";

/**
 * Renders every notification. {@link Notifications.Feed} shows only four, and specs
 * that share a Core get the status writes of every other spec.
 */
export const UncappedFeed = (): ReactElement => {
  const { statuses, silence } = Status.useNotifications();
  return (
    <>
      {statuses.map((status) => (
        <Status.Notification key={status.key} status={status} silence={silence} />
      ))}
    </>
  );
};

export interface ForwardProps {
  rules: Notifications.Rules;
  keyRules?: Notifications.KeyRules;
}

/**
 * Runs {@link Notifications.useForward} for the rules, as the main window does, and
 * renders {@link UncappedFeed}.
 */
export const Forward = ({ rules, keyRules = {} }: ForwardProps): ReactElement => {
  Notifications.useForward(rules, keyRules, Panel.useGetIsShown());
  return <UncappedFeed />;
};

/**
 * Renders {@link UncappedFeed} with {@link Notifications.useForward} for the rules,
 * once the client streams status writes.
 */
export const renderForward = async (
  client: Synnax,
  rules: Notifications.Rules,
  keyRules?: Notifications.KeyRules,
): Promise<void> => {
  await waitForStreamLive(client.connection);
  const { wrapper } = await createConsoleWrapper({ client });
  render(<Forward rules={rules} keyRules={keyRules} />, { wrapper });
};

/**
 * Writes the status of a thing with a unique message.
 * @returns the message of the status.
 */
export const writeStatus = async (
  client: Synnax,
  owner: resource.ID,
  variant: status.Variant,
): Promise<string> => {
  const { message } = await client.statuses.set({
    owner,
    name: "",
    variant,
    message: uniqueName("message"),
    time: Timestamp.now(),
  });
  return message;
};

/** @returns whether the rule holds the thing with the key in use. */
export const checkInUse = async (
  client: Synnax,
  { inUse }: Notifications.Rule,
  key: string,
): Promise<boolean> => {
  if (inUse == null) throw new Error("the rule must check use");
  return await inUse({ client, key });
};

/**
 * Writes an alarm and waits until it notifies. The Core streams statuses in write
 * order, so the forwarder has received every status written before it.
 */
export const settleWrites = async (client: Synnax): Promise<void> => {
  const message = uniqueName("settled");
  await client.statuses.set({
    key: uniqueName("alarm"),
    name: "",
    variant: "info",
    message,
    time: Timestamp.now(),
  });
  await screen.findByText(message);
};
