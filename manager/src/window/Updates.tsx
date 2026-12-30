// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Notice } from "@/window/Notice";

export interface UpdateOfferProps {
  /** Called when a button needs an answer before it acts. */
  onAsk: (question: Core.Question) => void;
}

/** What a person can do about the version now. Empty when there is nothing to do. */
export const UpdateOffer = ({ onAsk }: UpdateOfferProps): ReactElement | null => {
  const core = Native.useCore();
  const { latest, refused, state, update } = core;
  const waiting = Core.isWaiting(core);
  const icon = <Icon.Download className={CSS.BE("page", "notice-icon")} />;
  if (Core.isUpdateWaiting(core)) {
    const activities = state?.activities ?? [];
    return (
      <Notice
        icon={<Icon.Time className={CSS.BE("page", "notice-icon")} />}
        title={`${update?.to} installs later`}
        detail={
          activities.length === 0
            ? "Starts soon"
            : `Waits for ${installation.countRecordings(activities)}`
        }
      >
        <Change.Button size="small" change={{ type: "cancel_update" }}>
          Cancel
        </Change.Button>
        {Core.canAsk("resume_update", core) && (
          <Button.Button
            size="small"
            disabled={waiting}
            onClick={() => onAsk("resume_update")}
          >
            Update now
          </Button.Button>
        )}
      </Notice>
    );
  }
  if (update?.phase === "running" && core.condition !== "updating")
    return (
      <Notice
        icon={<Status.Indicator variant="loading" />}
        title={update.to == null ? "Checking the file" : `Getting ${update.to}`}
      />
    );
  if (update?.phase === "running") return null;
  if (core.check === "checking")
    return (
      <Notice
        icon={<Status.Indicator variant="loading" />}
        title="Checking for updates"
      />
    );
  if (Core.canAsk("update", core))
    return (
      <Notice icon={icon} title={`Version ${latest} is available`}>
        <Button.Button size="small" disabled={waiting} onClick={() => onAsk("update")}>
          Update
        </Button.Button>
      </Notice>
    );
  // The failure has the same button until the person dismisses it.
  if (refused != null && update == null && Core.canUpdate(core))
    return (
      <Notice icon={icon} title={`Version ${refused} did not work here`}>
        <Change.Button size="small" change={{ type: "retry_update" }}>
          Allow again
        </Change.Button>
      </Notice>
    );
  if (core.check === "failed")
    return (
      <Notice
        icon={<Icon.Warning />}
        status="warning"
        title="Can't check for updates"
        detail="Can't reach docs.synnaxlabs.com. Check the internet connection, or update from a file."
      />
    );
  if (core.check === "done" && latest == null)
    return (
      <Notice
        icon={<Icon.Check className={CSS.BE("page", "notice-icon")} />}
        title="This is the latest version"
      />
    );
  return null;
};

/**
 * Says that the last update failed, and why, and allows a version again that the Core
 * refuses since then. Empty when the update did not fail.
 */
export const UpdateFailure = (): ReactElement | null => {
  const { dismissUpdate } = Native.useBridge();
  const { update } = Native.useCore();
  if (update?.phase !== "failed") return null;
  const error = strings.completeSentence(update.error ?? "");
  return (
    <Notice
      icon={<Status.Indicator variant="error" />}
      status="error"
      title={installation.describeUpdateFailure(update)}
      detail={
        update.refused
          ? `${error} The Core put the data back. Fix the cause before you install ${update.to} again.`
          : error
      }
    >
      {update.refused && (
        <Change.Button size="small" change={{ type: "retry_update" }}>
          Allow again
        </Change.Button>
      )}
      <Button.Button size="small" onClick={dismissUpdate}>
        Dismiss
      </Button.Button>
    </Notice>
  );
};
