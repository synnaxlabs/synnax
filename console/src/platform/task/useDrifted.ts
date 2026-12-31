// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { z } from "zod";

import { formPath } from "@/platform/task/types";
import { useStatus } from "@/platform/task/useStatus";

/**
 * {@link task.drifted} against the values the form holds. Both hashes are
 * server-assigned, so an edit surfaces here once its autosave lands, not on keystroke.
 */
export const useDrifted = <Schema extends z.ZodType>(
  ctx?: Form.ContextValue<Schema>,
): boolean => {
  const configHash = Form.useFieldValue(formPath.configHash, { ctx });
  const rack = Form.useFieldValue(formPath.rack, { ctx, optional: true }) ?? undefined;
  const status = useStatus(ctx);
  return task.drifted({ configHash, rack, status });
};

/**
 * @returns whether a start must deploy the stored config and rack of the task first,
 * because the task has no instance built from them.
 */
export const undeployed = ({ configHash, rack, status }: task.DriftedParams): boolean =>
  status == null ||
  status.details.configHash !== configHash ||
  status.details.rack !== rack;

/** {@link undeployed} against the values the form holds. */
export const useUndeployed = (): boolean => {
  const configHash = Form.useFieldValue(formPath.configHash);
  const rack = Form.useFieldValue(formPath.rack, { optional: true }) ?? undefined;
  const status = useStatus();
  return undeployed({ configHash, rack, status });
};
