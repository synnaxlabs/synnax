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
  message?: string;
  /** The text of the submit button. Defaults to "Connect". */
  label?: string;
  onConnect: () => void;
  onCancel: () => void;
  onBack?: () => void;
}

export const ConnectFooter = ({
  reason,
  variant,
  message,
  label = "Connect",
  onConnect,
  onCancel,
  onBack,
}: ConnectFooterProps): ReactElement => {
  const busy = variant === "loading";
  Modals.useBusy(busy);
  let summary: ReactElement | null = null;
  if (reason != null)
    summary = <Status.Summary variant="warning" center={false} {...reason} />;
  else if (variant !== "success")
    summary = (
      <Status.Summary variant={variant} center={false}>
        {message != null && (
          <Status.Description el="span">{message}</Status.Description>
        )}
      </Status.Summary>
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
        <Button.Button
          status={status.keepVariants(variant, "loading")}
          onClick={onConnect}
          variant="filled"
          command={Shortcut.SUBMIT_COMMAND}
          shortcut
          disabled={reason != null}
        >
          {label}
        </Button.Button>
      </Nav.Bar.End>
    </Modal.Footer>
  );
};
