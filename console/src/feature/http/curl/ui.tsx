// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import type { ClipboardEvent, ReactElement } from "react";

import { format, is, type Note, parse, type Request } from "@/feature/http/curl/curl";
import { Clipboard } from "@/platform/clipboard";

export interface CopyMenuItemProps {
  server: http.server.Server;
  request: Request;
}

/** Copies the request of an endpoint as a cURL command with no secret in it. */
export const CopyMenuItem = ({ server, request }: CopyMenuItemProps): ReactElement => {
  const copy = Clipboard.useCopy();
  return (
    <Menu.Item
      itemKey="copyCurl"
      onClick={() => copy(format(server, request), "cURL command")}
    >
      <Icon.Copy />
      Copy as cURL
    </Menu.Item>
  );
};

/**
 * Sets the request of an endpoint from a cURL command.
 * @returns the notes of the changes that it made to the command.
 * @throws {Error} if the endpoint cannot send the request of the command.
 */
export type Apply = (request: Request) => Note[];

/**
 * @returns a paste handler for a field of an endpoint. A paste of a cURL command fills
 * in the request of the endpoint, and each change it made to the command shows as a
 * status. A paste of other text goes into the field.
 */
export const usePaste = (
  server: http.server.Server,
  apply: Apply,
): ((e: ClipboardEvent<HTMLInputElement | HTMLTextAreaElement>) => void) => {
  const addStatus = Status.useAdder();
  return (e) => {
    const text = e.clipboardData.getData("text/plain");
    if (!is(text)) return;
    e.preventDefault();
    let notes: Note[];
    try {
      const { request, notes: parsed } = parse(server, text);
      notes = [...parsed, ...apply(request)];
    } catch (err) {
      addStatus({
        variant: "error",
        message: "Failed to import cURL command",
        description: err instanceof Error ? err.message : String(err),
      });
      return;
    }
    for (const note of notes) addStatus(note);
  };
};
