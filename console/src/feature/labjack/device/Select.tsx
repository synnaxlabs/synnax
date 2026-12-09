// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { labjack } from "@synnaxlabs/client";

import { HARDWARE } from "@/feature/labjack/device/hardware";
import {
  TYPED_NONE_SELECTED_SOURCE,
  TYPED_SOURCE,
} from "@/feature/labjack/device/SelectTyped";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No LabJack devices connected";

const useConnect = (): Device.SelectConnect => {
  const find = Device.useFindModal();
  return {
    title: HARDWARE.title,
    open: () => find({ hardware: HARDWARE }),
    resource: labjack.device.TYPE_RESOURCE_ID,
  };
};

export const useNoneSelected = (): Device.NoneSelectedParams => ({
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: TYPED_NONE_SELECTED_SOURCE,
});

export const Select = () => {
  const configure = Device.useConfigureModal();
  const connect = useConnect();
  return (
    <Device.Select
      source={TYPED_SOURCE}
      onConfigure={(deviceKey) => configure({ deviceKey, hardware: HARDWARE })}
      emptyContent={EMPTY_CONTENT}
      icon={HARDWARE.icon}
      connect={connect}
    />
  );
};
