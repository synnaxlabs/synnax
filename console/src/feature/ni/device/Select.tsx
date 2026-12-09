// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";

import { HARDWARE } from "@/feature/ni/device/hardware";
import { TYPED_SOURCE } from "@/feature/ni/device/SelectTyped";
import { Device } from "@/platform/device";

export interface SelectProps extends Omit<
  Device.SelectProps,
  "onConfigure" | "emptyContent" | "connect" | "icon" | "source"
> {}

export const Select = (props: SelectProps) => {
  const configure = Device.useConfigureModal();
  const find = Device.useFindModal();
  return (
    <Device.Select
      {...props}
      source={TYPED_SOURCE}
      onConfigure={(deviceKey) => configure({ deviceKey, hardware: HARDWARE })}
      emptyContent="No NI devices connected"
      icon={HARDWARE.icon}
      connect={{
        title: HARDWARE.title,
        open: () => find({ hardware: HARDWARE }),
        resource: ni.device.TYPE_RESOURCE_ID,
      }}
    />
  );
};
