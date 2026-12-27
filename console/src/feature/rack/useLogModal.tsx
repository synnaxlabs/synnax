// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/rack/useLogModal.css";

import type { rack, Synnax as Client } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Rack } from "@synnaxlabs/pluto";
import { TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Core } from "@/platform/core";
import { CoreLog } from "@/platform/core-log";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

export interface LogModalParams {
  rackKey: rack.Key;
}

const Log = ({ rackKey }: Modals.ContentProps<LogModalParams, void>): ReactElement => {
  const driver = Rack.useResult({ key: rackKey }).data;
  const read = async (client: Client): Promise<CoreLog.Entry[]> =>
    (await client.racks.retrieveLog(rackKey)).map(CoreLog.fromInstallation);
  const { data, error } = Core.usePoll(read);
  const entries = data ?? [];
  const getCopyText = (): string =>
    [
      "Synnax Driver log",
      `Name: ${driver?.name ?? ""}`,
      `Version: ${driver?.version ?? "unknown"}`,
      `State: ${driver?.status?.message ?? "unknown"}`,
      `Copied: ${TimeStamp.now().toString("ISO", "UTC")}`,
      "",
      CoreLog.toText(entries),
    ].join("\n");
  return (
    <Modal.Frame className={CSS.B("rack-log")}>
      <Modal.Header icon={<Icon.Log />}>
        {["Log", ...(driver == null ? [] : [driver.name])]}
      </Modal.Header>
      <Modal.Body className={CSS.BE("rack-log", "body")} gap="medium">
        {error != null && (
          <Status.Summary
            level="small"
            variant="error"
            message="Failed to read the log"
            description={error.message}
          />
        )}
        {data?.length === 0 && (
          <Text.Text color={9}>
            The Driver has sent no log lines since the Core started. A Driver that logs
            in with a password cannot send its log.
          </Text.Text>
        )}
        <CoreLog.View
          entries={entries}
          showDate
          className={CSS.BE("rack-log", "lines")}
        />
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Copy variant="outlined" text={getCopyText}>
            Copy logs
          </Button.Copy>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

/** Opens a dialog that shows the newest log lines that a Driver sent to its Core. */
export const useLogModal = Modals.create<LogModalParams>(Log);
