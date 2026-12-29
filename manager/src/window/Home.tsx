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
import { Card, Cards, Copy, Line, Message } from "@/window/Card";
import { Certificate, CertificateWarning } from "@/window/Certificate";
import { Data } from "@/window/Data";
import { ErrorText } from "@/window/ErrorText";
import { Hero } from "@/window/Hero";
import { More } from "@/window/More";
import { Moved, Moving, Reach } from "@/window/Move";
import { Notice } from "@/window/Notice";
import { Recordings } from "@/window/Recordings";
import { Setup } from "@/window/Setup";
import { UpdateFailure, UpdateOffer } from "@/window/Updates";

const Summary = (props: Status.SummaryProps): ReactElement => (
  <div className={CSS.BE("window", "summary")}>
    <Status.Summary center {...props} />
  </div>
);

const Uptime = ({ started }: { started: TimeStamp }): ReactElement => {
  const uptime = Telem.Text.useTimeSpanSince(started);
  return (
    <Summary variant="success" message={`Running for ${uptime.toString("semantic")}`} />
  );
};

const State = (): ReactElement => {
  const core = Native.useCore();
  const { condition, state } = core;
  const healthy =
    !Core.isDiskFull(core) && !Core.isSetupLeft(core) && !Core.awaitsOlder(core);
  if (condition === "running" && state != null && healthy)
    return <Uptime started={state.started} />;
  const { variant, title, detail } = Core.describe(core);
  return <Summary variant={variant} message={title} description={detail} />;
};

export interface HomeProps {
  /** Called when a button needs an answer before it acts. */
  onAsk: (question: Core.Question) => void;
  /** Called when the person wants to use the data of an older Core. */
  onOlder: () => void;
  /** Called when the person opens the settings. */
  onSettings: () => void;
}

const Actions = ({
  onAsk,
  onSettings,
}: Pick<HomeProps, "onAsk" | "onSettings">): ReactElement | null => {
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
    case "moving":
      return null;
    case "running":
      return (
        <>
          <Button.Button
            disabled={waiting || !Core.canAsk("restart", core)}
            onClick={() => onAsk("restart")}
          >
            <Icon.Refresh />
            Restart
          </Button.Button>
          <Button.Button
            disabled={waiting}
            className={CSS.BE("page", "stop")}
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
          {core.state?.cause?.type === "port_in_use" && (
            <Button.Button disabled={waiting} onClick={onSettings}>
              Change port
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
  checks: Core.Check[];
}

const Checks = ({ checks }: ChecksProps): ReactElement => (
  <Card>
    <div className={CSS.BE("page", "list")}>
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
    </div>
  </Card>
);

/** What a person needs to connect to the Core. */
const Facts = (): ReactElement | null => {
  const core = Native.useCore();
  const { state, condition } = core;
  const reachable = condition === "running" || condition === "unknown";
  if (state == null || !reachable || state.addresses.length === 0) return null;
  const authority = Core.readAuthority(core);
  const local = state.addresses.every(({ loopback }) => loopback);
  return (
    <Card>
      {state.addresses.map(Core.formatAddress).map((address) => (
        <Line
          key={address}
          label="Address"
          tools={<Copy name="address" text={address} />}
        >
          {address}
        </Line>
      ))}
      {authority != null ? (
        <Certificate fingerprint={authority.fingerprint} />
      ) : (
        <Line label={local ? "Connections from" : "Security"}>
          {local ? "This computer only" : "None"}
        </Line>
      )}
    </Card>
  );
};

/** Offers the rules that Windows Firewall lacks. Empty when it has them. */
const Firewall = (): ReactElement | null => {
  const core = Native.useCore();
  const { condition, state, firewallOpen } = core;
  const networks = state?.settings?.listener?.networks ?? "none";
  if (condition !== "running" || firewallOpen !== false || networks === "none")
    return null;
  return (
    <Notice
      icon={<Icon.Warning />}
      status="warning"
      title="Windows Firewall may block others"
      detail="It has no rule for the Core."
    >
      <Change.Button
        size="small"
        change={{ type: "set", networks }}
        disabled={Core.isMoving(core)}
      >
        Add rule
      </Change.Button>
    </Notice>
  );
};

const Notes = (): ReactElement | null => {
  const { platform, showIcon } = Native.useBridge();
  const tray = platform === "windows" ? "system tray" : "menu bar";
  const { fileVault, iconHidden } = Native.useCore();
  if (!fileVault && !iconHidden) return null;
  return (
    <Card>
      {fileVault && (
        <Message color={9}>
          FileVault is on, so after a power loss the Core starts only when someone
          unlocks this Mac.
        </Message>
      )}
      {iconHidden && (
        <Line label={`This tool is not in the ${tray}.`}>
          <Button.Button size="small" onClick={showIcon}>
            {platform === "windows" ? "Add to system tray" : "Add to Menu Bar"}
          </Button.Button>
        </Line>
      )}
    </Card>
  );
};

const Foot = ({ onAsk, onOlder, onSettings }: HomeProps): ReactElement => (
  <div className={CSS.BE("page", "foot")}>
    <Button.Button variant="text" size="small" textColor={9} onClick={onSettings}>
      <Icon.Settings />
      Settings
    </Button.Button>
    <Change.Button change={{ type: "log" }} variant="text" size="small" textColor={9}>
      <Icon.Log />
      Log
    </Change.Button>
    <More onAsk={onAsk} onOlder={onOlder} />
  </div>
);

/** The state of the Core, what to do now, and the facts behind it. */
export const Home = ({ onAsk, onOlder, onSettings }: HomeProps): ReactElement => {
  const core = Native.useCore();
  const { condition, state, request, update, move } = core;
  const { error } = Core.describe(core);
  const setupLeft = Core.isSetupLeft(core);
  const idle = Core.awaitsOlder(core);
  const diskFull = Core.isDiskFull(core);
  return (
    <>
      <Hero>
        {/* A full disk is the first thing to read, and what follows needs the room. */}
        {!diskFull && <Logo.Mark className={CSS.BE("window", "mark")} />}
        <Flex.Box y align="center" gap="small" className={CSS.BE("page", "heading")}>
          <Text.Text level="h4" weight={500} color={11}>
            {Core.formatName(state)}
          </Text.Text>
          <State />
        </Flex.Box>
        {setupLeft && !idle && <Setup />}
        {!setupLeft && !idle && (
          <Flex.Box x gap="medium" justify="center">
            <Actions onAsk={onAsk} onSettings={onSettings} />
          </Flex.Box>
        )}
        {request?.error != null && (
          <div className={CSS.BE("window", "summary")}>
            <Change.Failure />
          </div>
        )}
      </Hero>
      <Cards>
        {/* The password comes first. The result stays until the person dismisses it. */}
        {!Core.isPasswordShared(core) && (
          <>
            <Moved />
            <Reach onSettings={onSettings} />
          </>
        )}
        <UpdateOffer onAsk={onAsk} />
        <UpdateFailure />
        {condition === "updating" && update != null && (
          <Checks checks={Core.listUpdateSteps(update)} />
        )}
        {condition === "running" && state != null && !setupLeft && (
          <Recordings activities={state.activities} diskFull={diskFull} />
        )}
        {error != null && <ErrorText>{error}</ErrorText>}
        {condition === "failed" && !idle && error == null && state != null && (
          <Checks checks={Core.listChecks(state)} />
        )}
        {!idle && <Facts />}
        <CertificateWarning />
        <Firewall />
        {move != null && Core.isMoving(core) ? (
          <Moving move={move} />
        ) : (
          condition !== "updating" && error == null && <Data />
        )}
        <Notes />
      </Cards>
      <Foot onAsk={onAsk} onOlder={onOlder} onSettings={onSettings} />
    </>
  );
};
