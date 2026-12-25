// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { Flux } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { z } from "zod";

import { Analytics } from "@/platform/analytics";
import type { ConnectProps } from "@/platform/device/types";
import { Rack } from "@/platform/rack";

interface Values {
  key: string;
  rack: rack.Key;
}

type Query = { key: string };

export interface CreateUseConnectFormParams<
  Schema extends z.ZodType<Values>,
> extends Pick<Flux.UseFormParams<Query, Schema>, "beforeValidate"> {
  /** The Flux form hook of the device. */
  useForm: Flux.UseForm<Query, Schema>;
  integration: rack.Integration;
  /** The name of the integration that the reason a rack blocks it shows. */
  name: string;
  /** The values of a new device. Its rack is the rack of the props. */
  initialValues: z.infer<Schema>;
}

/**
 * @returns a hook that runs the form of a connect step. The form edits the device of
 * deviceKey, or creates a device on the rack of the props. A save reports a new
 * connection to analytics and closes the step with the key of the device. The hook
 * also returns the rack of the form, and the reason that rack blocks the device.
 */
export const createUseConnectForm = <Schema extends z.ZodType<Values>>({
  useForm,
  integration,
  name,
  initialValues,
  beforeValidate,
}: CreateUseConnectFormParams<Schema>) => {
  const useConnectForm = ({
    deviceKey,
    rack: defaultRack,
    close,
    beforeSave,
  }: Pick<ConnectProps, "deviceKey" | "rack" | "close"> &
    Pick<Flux.UseFormParams<Query, Schema>, "beforeSave">) => {
    const { capture } = Analytics.use();
    const result = useForm({
      query: deviceKey == null ? null : { key: deviceKey },
      initialValues: { ...initialValues, rack: defaultRack ?? 0 },
      beforeValidate,
      beforeSave,
      afterSave: ({ get }) => {
        if (deviceKey == null) capture("device_connected", { integration });
        close(get(PATH.key).value);
      },
    });
    const rack = Form.useFieldValue(PATH.rack, { ctx: result.form });
    const reason = Rack.useBlockedReason({ integration, name, rack });
    return { ...result, rack, reason };
  };
  return useConnectForm;
};

const PATH = deep.path<Values>();
