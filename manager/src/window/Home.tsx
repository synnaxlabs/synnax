// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Logo } from "@synnaxlabs/lyra/logo";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import type { TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Connections } from "@/window/Connections";
import { CopyValue } from "@/window/CopyValue";
import { Group, Groups, Line } from "@/window/Group";
import { Hero, Space } from "@/window/Hero";
import { Recordings } from "@/window/Recordings";
import { Setup } from "@/window/Setup";
import { UpdateFailure, Updates } from "@/window/Updates";

const Summary = (props: Status.SummaryProps): ReactElement => (
  <div className={CSS.BE("window", "summary")}>
    <Status.Summary level="h5" {...props} />
  </div>
);

interface UptimeProps {
  host: string;
  started: TimeStamp;
}

const Uptime = ({ host, started }: UptimeProps): ReactElement => {
  const uptime = Telem.Text.useTimeSpanSince(started);
  return (
    <Summary
      variant="success"
      message="Running"
      description={`${host}, for ${uptime.toString("semantic")}`}
    />
  );
};

const State = (): ReactElement => {
  const core = Native.useCore();
  const { host, condition, state } = core;
  const healthy = !Core.isDiskFull(core) && !Core.isSetupLeft(core);
  if (condition === "running" && state != null && healthy)
    return <Uptime host={host} started={state.started} />;
  const { variant, title, detail } = Core.describe(core);
  return (
    <Summary
      variant={variant}
      message={title}
      description={detail.length > 0 ? detail : host}
    />
  );
};

export interface HomeProps {
  /** Called when a button needs an answer before it acts. */
  onAsk: (question: Core.Question) => void;
}

const Actions = ({ onAsk }: HomeProps): ReactElement | null => {
  const { check, openConsole } = Native.useBridge();
  const core = Native.useCore();
  const waiting = Core.isWaiting(core);
  const openButton = (
    <Button.Button variant="filled" onClick={openConsole}>
      <Icon.Browser />
      Open Console
    </Button.Button>
  );
  switch (core.condition) {
    case "starting":
    case "stopping":
    case "updating":
      return null;
    case "running":
      return (
        <>
          <Button.Button disabled={waiting} onClick={() => onAsk("restart")}>
            <Icon.Refresh />
            Restart
          </Button.Button>
          <Button.Button
            status="error"
            disabled={waiting}
            onClick={() => onAsk("stop")}
          >
            <Icon.Stop />
            Stop
          </Button.Button>
          {openButton}
        </>
      );
    case "held":
    case "stopped":
    case "crashed":
      return (
        <Change.Button
          change={{ type: "start" }}
          variant={core.condition === "held" ? "outlined" : "filled"}
        >
          <Icon.Play />
          Start Core
        </Change.Button>
      );
    case "failed":
      return (
        <>
          {Core.canAsk("port", core) && (
            <Button.Button disabled={waiting} onClick={() => onAsk("port")}>
              Use another port
            </Button.Button>
          )}
          <Change.Button change={{ type: "start" }} variant="filled">
            <Icon.Refresh />
            Try again
          </Change.Button>
        </>
      );
    case "unknown":
      return (
        <>
          <Button.Button onClick={check}>
            <Icon.Refresh />
            Check again
          </Button.Button>
          {openButton}
        </>
      );
  }
};

const OUTCOMES: Record<Core.Check["outcome"], Status.Variant> = {
  passed: "success",
  active: "loading",
  failed: "error",
  skipped: "disabled",
};

interface ChecksProps {
  title?: string;
  checks: Core.Check[];
}

const Checks = ({ title, checks }: ChecksProps): ReactElement => (
  <Group title={title}>
    {checks.map(({ label, result, outcome }) => (
      <Text.Text key={label} gap="medium" className={CSS.BE("window", "check")}>
        <Status.Indicator variant={OUTCOMES[outcome]} />
        <Text.Text el="span" color={outcome === "skipped" ? 8 : 10} grow>
          {label}
        </Text.Text>
        {result != null && (
          <Text.Text
            el="span"
            level="small"
            status={outcome === "failed" ? "error" : undefined}
            color={outcome === "failed" ? undefined : outcome === "skipped" ? 8 : 9}
          >
            {result}
          </Text.Text>
        )}
      </Text.Text>
    ))}
  </Group>
);

interface ErrorTextProps {
  children: string;
}

const ErrorText = ({ children }: ErrorTextProps): ReactElement => (
  <Group>
    <Line label="Error">
      <Button.Copy
        variant="text"
        size="tiny"
        textColor={8}
        text={children}
        tooltip="Copy error"
      />
    </Line>
    <Text.Text
      level="small"
      variant="code"
      color={10}
      overflow="wrap"
      className={CSS.BE("window", "error")}
    >
      {children}
    </Text.Text>
  </Group>
);

const Facts = ({ onAsk }: HomeProps): ReactElement | null => {
  const { state } = Native.useCore();
  if (state == null) return null;
  const { addresses, data } = state;
  return (
    <Group>
      {addresses.map(Core.formatAddress).map((address) => (
        <Line key={address} label="Address">
          <CopyValue name="address">{address}</CopyValue>
        </Line>
      ))}
      <Updates onAsk={onAsk} />
      {data.length > 0 && (
        <Line label="Data">
          <CopyValue name="path">{data}</CopyValue>
        </Line>
      )}
    </Group>
  );
};

const Notes = (): ReactElement | null => {
  const { platform, showIcon } = Native.useBridge();
  const [place, add] =
    platform === "windows"
      ? ["system tray", "Add to system tray"]
      : ["menu bar", "Add to Menu Bar"];
  const { fileVault, iconHidden } = Native.useCore();
  if (!fileVault && !iconHidden) return null;
  return (
    <Group>
      {fileVault && (
        <Text.Text level="small" color={9} overflow="wrap">
          FileVault is on, so after a power loss the Core starts only when someone
          unlocks this Mac.
        </Text.Text>
      )}
      {iconHidden && (
        <Line label={`This tool is not in the ${place}.`}>
          <Button.Button size="tiny" onClick={showIcon}>
            {add}
          </Button.Button>
        </Line>
      )}
    </Group>
  );
};

// It stands below the groups that scroll, so a long error never hides it.
const Help = (): ReactElement => (
  <Group>
    <Flex.Box x gap="small" justify="center">
      <Change.Button change={{ type: "log" }} size="small">
        <Icon.Log />
        Log
      </Change.Button>
      <Change.Button change={{ type: "support_file" }} size="small">
        <Icon.Export />
        Save support file
      </Change.Button>
    </Flex.Box>
  </Group>
);

/** The state of the Core, what to do now, and the facts behind it. */
export const Home = ({ onAsk }: HomeProps): ReactElement => {
  const core = Native.useCore();
  const { condition, state, request, update } = core;
  const { error } = Core.describe(core);
  const setupLeft = Core.isSetupLeft(core);
  return (
    <>
      <Hero>
        {/* A full disk is the first thing to read, and what follows needs the room. */}
        {!Core.isDiskFull(core) && (
          <>
            <Logo.Mark className={CSS.BE("window", "mark")} />
            <Space />
          </>
        )}
        <State />
        <Space />
        {setupLeft ? (
          <Setup />
        ) : (
          <Flex.Box x gap="small" justify="center">
            <Actions onAsk={onAsk} />
          </Flex.Box>
        )}
        {request?.error != null && (
          <>
            <Space />
            <div className={CSS.BE("window", "summary")}>
              <Change.Failure />
            </div>
          </>
        )}
      </Hero>
      <Groups>
        {condition === "updating" && update != null && (
          <Checks checks={Core.listUpdateSteps(update)} />
        )}
        <UpdateFailure />
        {condition === "running" && state != null && !setupLeft && (
          <Recordings activities={state.activities} diskFull={Core.isDiskFull(core)} />
        )}
        {error != null && <ErrorText>{error}</ErrorText>}
        {condition === "failed" && error == null && state != null && (
          <Checks title="Checks" checks={Core.listChecks(state)} />
        )}
        {condition === "failed" ? (
          <Group>
            <Updates onAsk={onAsk} />
          </Group>
        ) : (
          condition !== "updating" && <Facts onAsk={onAsk} />
        )}
        {!setupLeft && <Connections onAsk={onAsk} />}
        <Notes />
      </Groups>
      <Help />
    </>
  );
};
