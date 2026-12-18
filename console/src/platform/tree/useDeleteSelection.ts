// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, type Synnax } from "@synnaxlabs/client";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Access } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { useState } from "react";

import { Modals } from "@/platform/modals";
import { useItems } from "@/platform/tree/context";
import type { Delete, Items } from "@/platform/tree/item";
import type { ContextMenuProps } from "@/platform/tree/types";
import { useResources } from "@/platform/tree/useResource";

interface Batch {
  delete: Delete;
  keys: string[];
  /** The count of the resources, such as "2 line plots". */
  count: string;
  /** Whether the resources hold others, which a delete removes first. */
  holds: boolean;
}

interface Plan {
  /** The selected resources and everything inside them. */
  ids: resource.ID[];
  batches: Batch[];
  /** Whether the selection holds only empty containers, which delete with no prompt. */
  empty: boolean;
}

// Returns null when a type in the selection or its contents has no delete.
const createPlan = async (
  client: Synnax,
  items: Items,
  selected: resource.ID[],
): Promise<Plan | null> => {
  const types = [...new Set(selected.map(({ type }) => type))];
  if (types.some((type) => items[type]?.delete == null)) return null;
  const contents = await Promise.all(
    types.map(async (type) => {
      const keys = selected.filter((id) => id.type === type).map(({ key }) => key);
      return (await items[type]?.contents?.({ client, keys })) ?? [];
    }),
  );
  const ids = [
    ...new Map(
      [...selected, ...contents.flat()].map((id) => [resource.idToString(id), id]),
    ).values(),
  ];
  const batches: Batch[] = [];
  for (const type of new Set(ids.map((id) => id.type))) {
    const item = items[type];
    if (item?.delete == null) return null;
    const keys = ids.filter((id) => id.type === type).map(({ key }) => key);
    const noun = (item.typeName ?? type).toLowerCase();
    batches.push({
      delete: item.delete,
      keys,
      count: pluralize(noun, keys.length, true),
      holds: item.contents != null,
    });
  }
  const empty = contents.flat().length === 0 && batches.every(({ holds }) => holds);
  return { ids, batches, empty };
};

interface Failure {
  count: string;
  reason: Error;
}

const runBatches = async (
  batches: Batch[],
  props: Pick<ContextMenuProps, "client" | "store">,
): Promise<Failure[]> => {
  const results = await Promise.allSettled(
    batches.map(async ({ delete: del, keys }) => await del({ ...props, keys })),
  );
  return batches.flatMap(({ count }, i) => {
    const result = results[i];
    if (result.status === "fulfilled") return [];
    return [{ count, reason: errors.fromUnknown(result.reason) }];
  });
};

const sameIDs = (a: resource.ID[], b: resource.ID[]): boolean => {
  const keys = new Set(resource.idToString(a));
  return a.length === b.length && b.every((id) => keys.has(resource.idToString(id)));
};

export interface UseDeleteSelectionOptions {
  /** False skips the plan, and with it the read of the contents. */
  enabled?: boolean;
}

/**
 * Returns the handler that deletes the selection and everything inside it after one
 * prompt, or null when the selection cannot be deleted. A selection of only empty
 * containers deletes with no prompt. Resources that hold others delete last, and stay
 * when anything inside them fails.
 */
export const useDeleteSelection = (
  { selection: { ids }, state, client, store, handleError }: ContextMenuProps,
  { enabled = true }: UseDeleteSelectionOptions = {},
): (() => void) | null => {
  const items = useItems();
  const [plan, setPlan] = useState<Plan | null>(null);
  const idKeys = resource.idToString(ids);
  const selectionGranted = Access.useDeleteGranted(ids);
  const planned = enabled && selectionGranted;
  useAsyncEffect(
    async (signal) => {
      setPlan(null);
      if (!planned) return;
      try {
        const next = await createPlan(client, items, ids);
        if (!signal.aborted) setPlan(next);
      } catch (e) {
        if (!signal.aborted)
          handleError(e, "Failed to retrieve the resources to delete");
      }
    },
    [client, items, planned, idKeys.join()],
  );
  const granted = Access.useDeleteGranted(plan?.ids ?? ids);
  const resources = useResources(state, ids);
  const counts = plan?.batches.map(({ count }) => count).join(", ");
  const confirm = Modals.useConfirmDelete({
    type: "Resource",
    icon: "Delete",
    description: `${counts}. This action cannot be undone.`,
  });
  if (plan == null || !granted) return null;
  return () =>
    handleError(async () => {
      if (!plan.empty && !(await confirm(resources))) return;
      const current = await createPlan(client, items, ids);
      if (current == null || !sameIDs(plan.ids, current.ids))
        throw new Error(
          "The contents changed while the prompt was open. Open the menu again.",
        );
      const inner = plan.batches.filter(({ holds }) => !holds);
      const failures = await runBatches(inner, { client, store });
      if (failures.length === 0)
        failures.push(
          ...(await runBatches(
            plan.batches.filter(({ holds }) => holds),
            { client, store },
          )),
        );
      if (failures.length === 0) return;
      const heading = `Failed to delete ${failures.map(({ count }) => count).join(", ")}`;
      if (failures.length === 1) {
        handleError(failures[0].reason, heading);
        return;
      }
      const message = failures
        .map(({ count, reason }) => `${count}: ${reason.message}`)
        .join("\n");
      const cause = failures.map(({ reason }) => reason);
      handleError(new Error(message, { cause }), heading);
    }, "Failed to delete resources");
};
