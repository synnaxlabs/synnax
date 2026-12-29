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
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { CopyValue } from "@/window/CopyValue";
import { Group, Line } from "@/window/Group";

interface SettingProps {
  label: string;
  value: boolean;
  /** Whether the change starts with the click and no question comes first. */
  immediate?: boolean;
  onChange: (next: boolean) => void;
}

const Setting = ({
  label,
  value,
  immediate = false,
  onChange,
}: SettingProps): ReactElement => {
  const core = Native.useCore();
  return (
    <Line label={label}>
      {immediate && (
        <Text.Text level="small">
          <Change.Shield />
        </Text.Text>
      )}
      <Input.Switch
        size="tiny"
        aria-label={label}
        value={value}
        onChange={onChange}
        disabled={Core.isWaiting(core)}
      />
    </Line>
  );
};

type ConsoleUpdatesProps = Pick<installation.State, "consoleUpdates" | "addresses">;

/** Whether the Console can update the Core. The change interrupts nothing. */
const ConsoleUpdates = ({
  consoleUpdates,
  addresses,
}: ConsoleUpdatesProps): ReactElement => {
  const { change } = Native.useBridge();
  return (
    <>
      <Setting
        label="Allow updates from the Console"
        value={consoleUpdates}
        immediate
        onChange={(on) => change({ type: "set_console_updates", on })}
      />
      {consoleUpdates && !addresses.some(({ secure }) => secure) && (
        <Text.Text level="small" color={9} overflow="wrap">
          The Console can update the Core only when connections are encrypted.
        </Text.Text>
      )}
    </>
  );
};

interface CertificateProps {
  authority: installation.Authority;
}

// A person can correct the clock of the computer while the window is open.
const nextMinute = (now: TimeStamp): TimeStamp => now.add(TimeSpan.MINUTE);

const Certificate = ({ authority }: CertificateProps): ReactElement => {
  const { saveCertificate } = Native.useBridge();
  const warning = Core.describeDates(authority, useNow(nextMinute));
  return (
    <>
      <Line label="Certificate code">
        <CopyValue name="code">
          {installation.certificateCode(authority.fingerprint)}
        </CopyValue>
        <Button.Button
          variant="text"
          size="tiny"
          textColor={8}
          onClick={saveCertificate}
          tooltip="Save certificate"
          aria-label="Save certificate"
        >
          <Icon.Download />
        </Button.Button>
      </Line>
      {warning != null && (
        <Text.Text level="small" status="warning" overflow="wrap">
          {warning}
        </Text.Text>
      )}
    </>
  );
};

export interface ConnectionsProps {
  /** Called when a setting needs an answer before it changes. */
  onAsk: (question: Core.Question) => void;
}

/**
 * Who can connect to the Core, whether the Console can update it, and what other
 * computers need to trust it.
 */
export const Connections = ({ onAsk }: ConnectionsProps): ReactElement | null => {
  const core = Native.useCore();
  const connections = Core.readConnections(core);
  const authority = Core.readAuthority(core);
  if (core.condition !== "running" || core.state == null) return null;
  const { consoleUpdates, addresses } = core.state;
  return (
    <Group>
      {connections != null && (
        <>
          <Setting
            label="Encrypt connections"
            value={connections.encrypted}
            onChange={(on) => onAsk(on ? "encryption_on" : "encryption_off")}
          />
          <Setting
            label="Let other computers connect"
            value={connections.otherComputers}
            onChange={(on) => onAsk(on ? "other_computers_on" : "other_computers_off")}
          />
          {connections.otherComputers && core.firewallOpen === false && (
            <Flex.Box x align="center" gap="large">
              <Text.Text level="small" status="warning" overflow="wrap" grow>
                Windows Firewall may block other computers: it has no rule for the Core.
              </Text.Text>
              <Change.Button
                size="tiny"
                className={CSS.BE("window", "action")}
                change={{ type: "set_other_computers", on: true }}
              >
                Add rule
              </Change.Button>
            </Flex.Box>
          )}
        </>
      )}
      <ConsoleUpdates consoleUpdates={consoleUpdates} addresses={addresses} />
      {authority != null && <Certificate authority={authority} />}
    </Group>
  );
};
