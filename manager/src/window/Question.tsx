// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { Native } from "@/native";
import { Prompt } from "@/window/Prompt";

const ICONS: Record<Core.Question, ReactElement> = {
  stop: <Icon.Stop />,
  restart: <Icon.Refresh />,
  update: <Icon.Download />,
  update_file: <Icon.Download />,
  resume_update: <Icon.Download />,
  go_back: <Icon.Undo />,
  move: <Icon.Folder />,
  uninstall: <Icon.Delete />,
};

const VARIANTS: Partial<Record<Core.Question, "stop" | "update">> = {
  stop: "stop",
  uninstall: "stop",
  update: "update",
  update_file: "update",
  resume_update: "update",
};

interface AnswerProps {
  close: () => void;
}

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
  switch (question) {
    case "stop":
      return (
        <Change.Button {...props} change={{ type: "stop" }} status="error">
          Stop
        </Change.Button>
      );
    case "restart":
      return (
        <Change.Button
          {...props}
          change={{ type: "restart" }}
          status={interrupts ? "error" : undefined}
        >
          Restart
        </Change.Button>
      );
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
    case "move":
      return (
        <Change.Button
          {...props}
          change={{ type: "move" }}
          status={interrupts ? "error" : undefined}
        >
          Move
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

/** The question before a change of the Core. */
export const Question = ({ question, close }: QuestionProps): ReactElement => {
  const core = Native.useCore();
  const activities = Core.listInterrupted(core);
  return (
    <Prompt
      icon={ICONS[question]}
      variant={VARIANTS[question]}
      activities={activities}
      onCancel={close}
      {...Core.describeQuestion(question, core)}
    >
      <Button.Button onClick={close} autoFocus>
        Cancel
      </Button.Button>
      <Answers question={question} interrupts={activities.length > 0} close={close} />
    </Prompt>
  );
};
