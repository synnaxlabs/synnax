// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { uuid } from "@synnaxlabs/x";
import { screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import { renderWithDeviceForm } from "@/platform/device/testutil";

const OWN = uuid.create();

describe("createSelect", () => {
  describe("useNoneSelected", () => {
    it.each([
      { device: {}, holder: "no project", message: "No device selected" },
      {
        device: { project: OWN },
        holder: "its project",
        message: "No device selected",
      },
      {
        device: { project: uuid.create() },
        holder: "another project",
        message: "No test devices connected",
      },
    ])(
      "should say '$message' when $holder holds the only device",
      async ({ device, message }) => {
        const { useNoneSelected } = Device.createSelect({
          source: {
            List: () => null,
            resourceID: ni.device.resourceID,
            retrieve: async () => await Promise.resolve({ rack: 1, configured: true }),
          },
          integration: { title: "test hardware", icon: <Icon.Device /> },
          emptyContent: "No test devices connected",
          useConnectModal: () => async () => await Promise.resolve(null),
          useMultiple: () => [device],
        });
        const NoneSelected = (): ReactElement => (
          <Device.NoneSelected {...useNoneSelected()} onConfigure={() => {}} />
        );
        await renderWithDeviceForm(<NoneSelected />, { deviceKey: "", project: OWN });
        expect(await screen.findByText(message)).toBeTruthy();
      },
    );
  });
});
