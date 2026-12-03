// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@synnaxlabs/client";
import { Modal } from "@synnaxlabs/lyra/modal";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Device } from "@/platform/device";
import { Modals } from "@/platform/modals";
import {
  findButton,
  pressEscape,
  pressSaveTrigger,
  renderModalOpener,
} from "@/platform/modals/testutil";
import type { Rack } from "@/platform/rack";

interface FooterParams {
  variant: status.Variant;
  onBack: () => void;
  onConnect?: () => void;
  reason?: Rack.BlockedReason;
}

const Footer: Modals.Content<FooterParams, void> = ({
  variant,
  onBack,
  onConnect = () => {},
  reason,
  close,
}) => (
  <Modal.Frame>
    <Device.ConnectFooter
      reason={reason ?? null}
      variant={variant}
      onConnect={onConnect}
      onCancel={() => close()}
      onBack={onBack}
    />
  </Modal.Frame>
);

const useOpen = Modals.create(Footer);

describe("ConnectFooter", () => {
  it("should hold the dialog, Back, and Cancel while it connects", async () => {
    const onBack = vi.fn();
    await renderModalOpener(useOpen, [{ variant: "loading", onBack }]);
    fireEvent.click(findButton("Back"));
    fireEvent.click(findButton("Cancel"));
    await pressEscape();
    expect(onBack).not.toHaveBeenCalled();
    expect(screen.queryByText("Back")).not.toBeNull();
  });

  it("should show what blocks Connect and what to do about it", async () => {
    const reason = {
      message: "Driver not running",
      description: "Start the Driver on Node 1.",
    };
    await renderModalOpener(useOpen, [{ variant: "success", onBack: vi.fn(), reason }]);
    expect(await screen.findByText("Driver not running")).toBeTruthy();
    expect(screen.getByText("Start the Driver on Node 1.")).toBeTruthy();
  });

  it("should connect on the save shortcut", async () => {
    const onConnect = vi.fn();
    await renderModalOpener(useOpen, [
      { variant: "success", onBack: vi.fn(), onConnect },
    ]);
    await act(async () => pressSaveTrigger());
    expect(onConnect).toHaveBeenCalledOnce();
  });

  it("should close the dialog on Cancel", async () => {
    await renderModalOpener(useOpen, [{ variant: "success", onBack: vi.fn() }]);
    fireEvent.click(findButton("Cancel"));
    await waitFor(() => expect(screen.queryByText("Back")).toBeNull());
  });

  it("should let Escape close the dialog when idle", async () => {
    await renderModalOpener(useOpen, [{ variant: "success", onBack: vi.fn() }]);
    await pressEscape();
    expect(screen.queryByText("Back")).toBeNull();
  });
});
