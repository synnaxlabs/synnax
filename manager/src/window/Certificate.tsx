// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Core } from "@/core";
import { Native } from "@/native";
import { Card, Copy, Line, Message } from "@/window/Card";

// A person can correct the clock of the computer while the window is open.
const nextMinute = (now: TimeStamp): TimeStamp => now.add(TimeSpan.MINUTE);

/** Warns about the dates of the certificate. Empty when they are fine. */
export const CertificateWarning = (): ReactElement | null => {
  const authority = Core.readAuthority(Native.useCore());
  const now = useNow(nextMinute);
  const warning = authority == null ? null : Core.describeDates(authority, now);
  if (warning == null) return null;
  return (
    <Card>
      <Message status="warning">{warning}</Message>
    </Card>
  );
};

/** What other computers must trust. */
export const Certificate = ({ fingerprint }: { fingerprint: string }): ReactElement => {
  const { saveCertificate } = Native.useBridge();
  const code = installation.certificateCode(fingerprint);
  return (
    <Line
      label="Certificate code"
      tools={
        <>
          <Button.Button
            variant="text"
            size="tiny"
            textColor={9}
            onClick={saveCertificate}
            tooltip="Save certificate"
            aria-label="Save certificate"
          >
            <Icon.Download />
          </Button.Button>
          <Copy name="code" text={code} />
        </>
      }
    >
      {code}
    </Line>
  );
};
