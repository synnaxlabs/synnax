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
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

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
      {immediate && <Change.Lock />}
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

/** Whether the Console can update the Core. The change interrupts nothing. */
const ConsoleUpdates = (): ReactElement | null => {
  const { change } = Native.useBridge();
  const core = Native.useCore();
  if (core.condition !== "running" || core.state == null) return null;
  const { consoleUpdates, addresses } = core.state;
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

const Certificate = ({ authority }: CertificateProps): ReactElement => {
  const { saveCertificate } = Native.useBridge();
  const [now] = useState(() => TimeStamp.now());
  const expiry = Core.describeExpiry(authority, now);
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
      {expiry != null && (
        <Text.Text level="small" status="warning" overflow="wrap">
          {expiry}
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
  if (core.condition !== "running") return null;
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
            <Line label="Windows Firewall has no rule for the Core.">
              <Change.Button
                size="tiny"
                className={CSS.BE("window", "action")}
                change={{ type: "set_other_computers", on: true }}
              >
                Add rule
              </Change.Button>
            </Line>
          )}
        </>
      )}
      <ConsoleUpdates />
      {authority != null && <Certificate authority={authority} />}
    </Group>
  );
};
