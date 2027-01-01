// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, status, type Synnax as Client } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, id, strings } from "@synnaxlabs/x";

import { Modals } from "@/platform/modals";
import { Task } from "@/platform/task";

const devicePath = deep.path<{ config: { device: string } }>().config.device;

export interface SearchResult<F> {
  found: F[];
  /** Why found does not hold everything. */
  missing?: string;
}

export interface UseAddFoundProps<F, C extends Task.Channel> {
  /** The path of the channels in the task form. */
  path: deep.Path<C[]>;
  /** The key of the device that a search reads. */
  device: string;
  /** The singular nouns for the device, what a search finds, and what holds it. */
  nouns: Record<"device" | "found" | "source", string>;
  /** Says how a new channel gets its name. */
  namingNote: string;
  /** @returns the channels to add for what a search found, less what the task has. */
  newChannels: (found: F[]) => C[];
}

export interface AddFoundParams<F> {
  /** The names of the things that the search looks in. */
  sources: string[];
  search: (client: Client) => Promise<SearchResult<F>>;
}

/**
 * @returns a function that searches a device, asks the user to confirm what it found,
 * and adds a channel to the task for each. A status shows the search and its result.
 */
export const useAddFound = <F, C extends Task.Channel>({
  path,
  device,
  nouns,
  namingNote,
  newChannels,
}: UseAddFoundProps<F, C>): ((params: AddFoundParams<F>) => void) => {
  const ctx = Form.useContext();
  const addChannels = Task.useAddChannels(path);
  const client = Synnax.use();
  const confirm = Modals.useConfirm();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return ({ sources, search }) =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const key = id.create();
      const name = sources.length === 1 ? sources[0] : "";
      addStatus({
        key,
        variant: "loading",
        name,
        message: `Searching for ${nouns.found}s`,
      });
      // Another device mounts another body, but this search still writes to the form.
      const moved = (): boolean => {
        if (ctx.get(devicePath).value === device) return false;
        addStatus({
          key,
          variant: "warning",
          name,
          message: `Added no ${nouns.found}s`,
          description: `The task moved to another ${nouns.device} during the search.`,
        });
        return true;
      };
      let result: SearchResult<F>;
      try {
        result = await search(client);
      } catch (e) {
        addStatus({
          ...status.fromException(e, `Failed to search for ${nouns.found}s`),
          key,
          name,
        });
        return;
      }
      if (moved()) return;
      const { found, missing } = result;
      const count = newChannels(found).length;
      if (count === 0) {
        const target = `the ${nouns.source}${sources.length === 1 ? "" : "s"}`;
        const reason =
          found.length === 0
            ? `No ${nouns.found}s are under ${target}.`
            : `The task already has every ${nouns.found} under ${target}.`;
        addStatus({
          key,
          variant: "warning",
          name,
          message: `Found no new ${nouns.found}s`,
          description: missing == null ? reason : `${reason} ${missing}`,
        });
        return;
      }
      addStatus({
        key,
        variant: "success",
        name,
        message: `Found ${strings.count(count, `new ${nouns.found}`)}`,
      });
      const source = name === "" ? strings.count(sources.length, nouns.source) : name;
      const confirmed = await confirm({
        message: `Add ${strings.count(count, nouns.found)} from ${source}?`,
        description: missing ?? namingNote,
        confirm: { label: "Add", variant: "success" },
      });
      if (confirmed !== true || moved()) return;
      addChannels(newChannels(found));
    }, `Failed to add the ${nouns.found}s of a ${nouns.source}`);
};
