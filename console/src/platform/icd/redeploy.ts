// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { type Flux, ICD as PICD } from "@synnaxlabs/pluto";
import { deep, primitive, strings } from "@synnaxlabs/x";

import { Device } from "@/platform/device";

const path = deep.path<{ config: { device: string } }>();

/** A device whose edits change what a task deploys. */
export interface RedeployDevice {
  /** What the Console calls the device, such as "bus". */
  noun: string;
  /** Absent while the device loads, and when no device has the key. */
  name?: string;
}

/**
 * Creates a hook that returns the device that a task form's config names, or undefined
 * while it names none.
 * @param noun - What the Console calls the device, such as "bus".
 * @param useResult - The device's retrieve result hook.
 */
export const createUseRedeployDevice = (
  noun: string,
  useResult: Flux.UseResult<{ key: string }, { name: string }>,
) => {
  const useDevice = Device.createUseFromConfig(useResult);
  const useRedeployDevice = (): RedeployDevice | undefined => {
    const key = Form.useFieldValue(path.config.device, { optional: true });
    const name = useDevice()?.name;
    return primitive.isZero(key) ? undefined : { noun, name };
  };
  return useRedeployDevice;
};

/**
 * Returns the tooltip of Redeploy for a task that uses the ICDs of keys and, for an
 * integration that deploys it, device. An edit to one of them changes what the task
 * deploys, so the tooltip names each one, the ICDs in the order of keys. Returns
 * undefined for a task that uses none, and while the name of one is unknown.
 */
export const useRedeployTooltip = (
  keys: icd.Key[],
  device?: RedeployDevice,
): string | undefined => {
  // The client returns the ICDs in the order of keys, each once.
  const { data } = PICD.useResultMultiple(keys.length === 0 ? null : { keys });
  const used: string[] = [];
  if (device != null) {
    if (device.name == null) return undefined;
    used.push(`the ${device.noun} ${device.name}`);
  }
  if (keys.length > 0) {
    if (data == null) return undefined;
    const names = strings.naturalLanguageJoin(data.map(({ name }) => name));
    used.push(`the ${data.length === 1 ? "ICD" : "ICDs"} ${names}`);
  }
  const [first, second] = used;
  if (first == null) return undefined;
  const parts =
    second == null ? `This task or ${first}` : `This task, ${first}, or ${second}`;
  return `${parts} changed since deploy. Redeploy to apply.`;
};
