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
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Logo } from "@synnaxlabs/lyra/logo";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type ReactElement, useState } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Groups } from "@/window/Group";
import { Hero, Space } from "@/window/Hero";
import { Recordings } from "@/window/Recordings";

const ICONS: Record<Core.Question, ReactElement> = {
  stop: <Icon.Stop />,
  restart: <Icon.Refresh />,
  port: <Icon.Edit />,
  encryption_on: <Icon.Lock />,
  encryption_off: <Icon.Unlock />,
  other_computers_on: <Icon.Computer />,
  other_computers_off: <Icon.Computer />,
  update: <Icon.Download />,
  update_file: <Icon.Download />,
  resume_update: <Icon.Download />,
  go_back: <Icon.Undo />,
  uninstall: <Icon.Delete />,
};

const PORTS = { lower: 1, upper: 65536 };

interface AnswerProps {
  close: () => void;
}

const Port = ({ close }: AnswerProps): ReactElement => {
  const { state } = Native.useCore();
  const taken = state?.cause?.type === "port_in_use" ? state.cause.port : 0;
  const [port, setPort] = useState(Math.min(taken + 1, PORTS.upper - 1));
  return (
    <>
      <Input.Item label="New port" className={CSS.BE("window", "port")}>
        <Input.Numeric
          value={port}
          onChange={setPort}
          bounds={PORTS}
          integer
          showDragHandle={false}
          autoFocus
        />
      </Input.Item>
      <Space />
      <Flex.Box x gap="small" justify="center">
        <Button.Button onClick={close}>Cancel</Button.Button>
        <Change.Button
          change={{ type: "set_port", port }}
          onAsk={close}
          variant="filled"
          disabled={port === taken}
        >
          Use port {port}
        </Change.Button>
      </Flex.Box>
    </>
  );
};

interface UpdateProps extends AnswerProps {
  /** Returns the change that installs the update, now or once nothing records. */
  makeChange: (whenIdle: boolean) => Core.Change;
  interrupts: boolean;
}

const Update = ({ makeChange, interrupts, close }: UpdateProps): ReactElement => (
  <>
    <Change.Button
      change={makeChange(false)}
      onAsk={close}
      variant={interrupts ? "outlined" : "filled"}
    >
      {interrupts ? "Update now" : "Update"}
    </Change.Button>
    {interrupts && (
      <Change.Button change={makeChange(true)} onAsk={close} variant="filled">
        After recording
      </Change.Button>
    )}
  </>
);

export interface QuestionProps extends AnswerProps {
  question: Core.Question;
}

interface AnswersProps extends QuestionProps {
  interrupts: boolean;
}

const Answers = ({ question, interrupts, close }: AnswersProps): ReactElement => {
  const { latest = "" } = Native.useCore();
  const props = { onAsk: close, variant: "filled" } as const;
  const interruptStatus = interrupts ? "error" : undefined;
  switch (question) {
    case "port":
      return <Port close={close} />;
    case "stop":
      return (
        <Change.Button {...props} change={{ type: "stop" }} status="error">
          Stop
        </Change.Button>
      );
    case "restart":
      return (
        <Change.Button {...props} change={{ type: "restart" }} status={interruptStatus}>
          Restart
        </Change.Button>
      );
    case "encryption_on":
    case "encryption_off": {
      const on = question === "encryption_on";
      return (
        <Change.Button
          {...props}
          change={{ type: "set_encryption", on }}
          status={on ? interruptStatus : "error"}
        >
          {on ? "Encrypt" : "Stop encrypting"}
        </Change.Button>
      );
    }
    case "other_computers_on":
    case "other_computers_off": {
      const on = question === "other_computers_on";
      return (
        <Change.Button
          {...props}
          change={{ type: "set_other_computers", on }}
          status={on ? interruptStatus : "error"}
        >
          {on ? "Let them connect" : "Only this computer"}
        </Change.Button>
      );
    }
    case "update":
      return (
        <Update
          makeChange={(whenIdle) => ({ type: "update", version: latest, whenIdle })}
          interrupts={interrupts}
          close={close}
        />
      );
    case "update_file":
      return (
        <Update
          makeChange={(whenIdle) => ({ type: "update_file", whenIdle })}
          interrupts={interrupts}
          close={close}
        />
      );
    case "resume_update":
      return (
        <Change.Button {...props} change={{ type: "resume_update" }}>
          Update now
        </Change.Button>
      );
    case "go_back":
      return (
        <Change.Button {...props} change={{ type: "go_back" }} status="error">
          Go back
        </Change.Button>
      );
    case "uninstall":
      return (
        <Change.Button {...props} change={{ type: "uninstall" }} status="error">
          Uninstall
        </Change.Button>
      );
  }
};

/** The question before a change. It takes over the window. */
export const Question = ({ question, close }: QuestionProps): ReactElement => {
  const core = Native.useCore();
  const { message, detail } = Core.describeQuestion(question, core);
  // The tasks that a person must start again come first, so a long list hides none.
  const activities = Core.listInterrupted(question, core).toSorted(
    (a, b) =>
      Number(installation.staysStopped(b)) - Number(installation.staysStopped(a)),
  );
  const interrupts = activities.length > 0;
  const diskFull = Core.isDiskFull(core);
  return (
    <div
      role="alertdialog"
      aria-label={message}
      className={CSS.BE("window", "question")}
      onKeyDown={(e) => {
        if (e.key === "Escape") close();
      }}
    >
      <Hero>
        <Logo.Mark
          className={CSS.cls(
            CSS.BE("window", "mark"),
            CSS.BEM("window", "mark", question),
          )}
        >
          {ICONS[question]}
        </Logo.Mark>
        <Space />
        <Flex.Box y align="center" gap="medium">
          <Text.Text level="h5" weight={500} color={11}>
            {message}
          </Text.Text>
          <Status.Description
            level="small"
            color={9}
            overflow="wrap"
            className={CSS.BE("window", "detail")}
          >
            {detail}
          </Status.Description>
        </Flex.Box>
        <Space />
        {question === "port" ? (
          <Port close={close} />
        ) : (
          <Flex.Box x gap="small" justify="center">
            <Button.Button onClick={close} autoFocus>
              Cancel
            </Button.Button>
            <Answers question={question} interrupts={interrupts} close={close} />
          </Flex.Box>
        )}
      </Hero>
      {interrupts && (
        <Groups>
          <Recordings
            title={diskFull ? "Not being saved" : "Recording now"}
            activities={activities}
            markStaysStopped
            diskFull={diskFull}
          />
        </Groups>
      )}
    </div>
  );
};
