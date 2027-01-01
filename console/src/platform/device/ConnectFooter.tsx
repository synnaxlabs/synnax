// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";
import type { Rack } from "@/platform/rack";

export interface ConnectFooterProps {
  /** The result of `Rack.useBlockedReason`. A reason blocks Connect. */
  reason: Rack.BlockedReason | null;
  variant: status.Variant;
  /** What went wrong, in one short line. */
  message?: string;
  /** Why it went wrong, and what to do now. */
  description?: string;
  /** Whether a connection test runs. Cancel and Back stop it. */
  testing?: boolean;
  /** Whether onConnect saves with no connection test. The button then says Save. */
  untested?: boolean;
  onConnect: () => void;
  /** Saves the device after a failed test. Adds a "Save anyway" action. */
  onSaveAnyway?: () => void;
  onCancel: () => void;
  onBack?: () => void;
}

export const ConnectFooter = ({
  reason,
  variant,
  message,
  description,
  testing = false,
  untested = false,
  onConnect,
  onSaveAnyway,
  onCancel,
  onBack,
}: ConnectFooterProps): ReactElement => {
  const busy = variant === "loading" && !testing;
  Modals.useBusy(busy);
  let summary: ReactElement | null = null;
  if (reason != null)
    summary = <Status.Summary variant="warning" center={false} {...reason} />;
  else if (variant !== "success" && variant !== "loading")
    summary = (
      <Status.Summary
        variant={variant}
        message={message}
        description={description}
        center={false}
      />
    );
  return (
    <Modal.Footer>
      <Nav.Bar.Start gap="small">
        {onBack != null && (
          <Button.Button variant="text" onClick={onBack} disabled={busy}>
            <Icon.Arrow.Left />
            Back
          </Button.Button>
        )}
        {summary}
      </Nav.Bar.Start>
      <Nav.Bar.End x align="center">
        <Button.Button
          variant="outlined"
          onClick={onCancel}
          disabled={busy}
          shortcut={Shortcut.CANCEL_COMMAND}
        >
          Cancel
        </Button.Button>
        {onSaveAnyway != null && (
          <Button.Button
            variant="outlined"
            onClick={onSaveAnyway}
            disabled={reason != null}
          >
            Save anyway
          </Button.Button>
        )}
        <Button.Button
          status={status.keepVariants(variant, "loading")}
          onClick={onConnect}
          variant="filled"
          command={Shortcut.SUBMIT_COMMAND}
          shortcut
          disabled={reason != null}
        >
          {untested ? "Save" : "Connect"}
        </Button.Button>
      </Nav.Bar.End>
    </Modal.Footer>
  );
};
