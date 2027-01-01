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
  pressSubmit,
  renderModalOpener,
} from "@/platform/modals/testutil";
import type { Rack } from "@/platform/rack";
import { resizePage } from "@/testutil";

interface FooterParams {
  variant: status.Variant;
  message?: string;
  description?: string;
  onBack?: () => void;
  onConnect?: () => void;
  onSaveAnyway?: () => void;
  testing?: boolean;
  reason?: Rack.BlockedReason;
}

const Footer: Modals.Content<FooterParams, void> = ({
  variant,
  message,
  description,
  onBack,
  onConnect = () => {},
  onSaveAnyway,
  testing,
  reason,
  close,
}) => (
  <Modal.Frame>
    <Modal.Body>Content</Modal.Body>
    <Device.ConnectFooter
      reason={reason ?? null}
      variant={variant}
      message={message}
      description={description}
      testing={testing}
      onConnect={onConnect}
      onSaveAnyway={onSaveAnyway}
      onCancel={() => close()}
      onBack={onBack}
    />
  </Modal.Frame>
);

const useOpen = Modals.create(Footer);

describe("ConnectFooter", () => {
  it("should hold the dialog, Back, and Cancel while it saves", async () => {
    const onBack = vi.fn();
    await renderModalOpener(useOpen, [{ variant: "loading", onBack }]);
    fireEvent.click(findButton("Back"));
    fireEvent.click(findButton("Cancel"));
    await pressEscape();
    expect(onBack).not.toHaveBeenCalled();
    expect(screen.queryByText("Back")).not.toBeNull();
  });

  it("should let Back, Cancel, and Escape stop a connection test", async () => {
    const onBack = vi.fn();
    const testing = { variant: "loading", testing: true, onBack } as const;
    await renderModalOpener(useOpen, [testing]);
    expect(findButton("Cancel")).toBeEnabled();
    fireEvent.click(findButton("Back"));
    expect(onBack).toHaveBeenCalledOnce();
    await pressEscape();
    expect(screen.queryByText("Back")).toBeNull();
  });

  it("should show one spinner during a connection test, on Connect", async () => {
    await renderModalOpener(useOpen, [{ variant: "loading", testing: true }]);
    const spinners = screen.getByRole("dialog").querySelectorAll(".lyra-icon--loading");
    expect(spinners).toHaveLength(1);
    expect(findButton("Connect").contains(spinners[0])).toBe(true);
  });

  it("should offer Save anyway between Cancel and Connect", async () => {
    const onSaveAnyway = vi.fn();
    await renderModalOpener(useOpen, [{ variant: "error", onSaveAnyway }]);
    const left = (name: string) => findButton(name).getBoundingClientRect().left;
    expect(left("Save anyway")).toBeGreaterThan(left("Cancel"));
    expect(left("Connect")).toBeGreaterThan(left("Save anyway"));
    fireEvent.click(findButton("Save anyway"));
    expect(onSaveAnyway).toHaveBeenCalledOnce();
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

  it("should show code in the reason of a failure as code", async () => {
    await renderModalOpener(useOpen, [
      {
        variant: "error",
        message: "Failed to connect",
        description: "Cannot reach `opc.tcp://host:4840`.",
      },
    ]);
    const code = await screen.findByRole("code");
    expect(code.textContent).toBe("opc.tcp://host:4840");
  });

  it("should start the blocked reason and its description on the content edge of the body", async () => {
    const reason = {
      message: "No running Driver has OPC UA enabled",
      description: "Start a Driver.",
    };
    await resizePage(1200, 800);
    await renderModalOpener(useOpen, [{ variant: "success", reason }]);
    const message = await screen.findByText(reason.message);
    const description = screen.getByText(reason.description);
    const body = screen.getByText("Content");
    const contentEdge =
      body.getBoundingClientRect().left +
      parseFloat(getComputedStyle(body).paddingLeft);
    const summary = message.parentElement!.getBoundingClientRect();
    expect(summary.left).toBe(contentEdge);
    expect(description.getBoundingClientRect().left).toBe(summary.left);
  });

  it("should connect on the save shortcut", async () => {
    const onConnect = vi.fn();
    await renderModalOpener(useOpen, [
      { variant: "success", onBack: vi.fn(), onConnect },
    ]);
    await act(async () => pressSubmit());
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
