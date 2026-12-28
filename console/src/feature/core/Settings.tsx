// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core/Settings.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { url } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Backup } from "@/feature/core/Backup";
import { Connection } from "@/platform/connection";
import { CSS } from "@/platform/css";
import { Origin } from "@/platform/origin";
import { Page } from "@/platform/page";
import { Settings as PlatformSettings } from "@/platform/settings";
import { Version } from "@/platform/version";
import { Session } from "@/session";

/** The connected Core: its address, connection status, and version, and a backup. */
export const Settings = (): ReactElement | null => {
  const status = Synnax.useConnectionStatus();
  const { variant, details } = status;
  const core = Session.Core.useSelectSelected();
  // The Core of the prototype is a build with no release, so its stand-in names one.
  const here = Origin.useHere();
  const version = here?.version ?? details.nodeVersion;
  if (core == null) return null;
  const address = url.formatAddress(core.host, core.port);
  return (
    <Page.Card title="Core">
      <PlatformSettings.Entry label="Address">
        <Flex.Box x align="center" gap="small">
          <Text.Text color={10} className={CSS.BE("core-settings", "value")}>
            {address}
          </Text.Text>
          <Button.Copy
            variant="text"
            size="small"
            text={address}
            tooltip="Copy address"
          />
        </Flex.Box>
      </PlatformSettings.Entry>
      <PlatformSettings.Entry label="Status">
        <Text.Text status={variant}>{Connection.label(status)}</Text.Text>
      </PlatformSettings.Entry>
      {version != null && (
        <PlatformSettings.Entry label="Version">
          <Text.Text color={10} className={CSS.BE("core-settings", "value")}>
            {Version.format(version)}
          </Text.Text>
        </PlatformSettings.Entry>
      )}
      <Backup />
    </Page.Card>
  );
};
