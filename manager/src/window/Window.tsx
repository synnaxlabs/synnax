// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/window/Window.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { type ReactElement, useEffect, useState } from "react";

import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Home } from "@/window/Home";
import { Older } from "@/window/Older";
import { Question } from "@/window/Question";
import { Settings } from "@/window/Settings";
import { TitleBar } from "@/window/TitleBar";

/** The window of the tool. */
export const Window = (): ReactElement => {
  const bridge = Native.useBridge();
  const core = Native.useCore();
  const [question, setQuestion] = useState<Core.Question | null>(null);
  // What the person changed on the page with the settings, or null while it is closed.
  // It stays when the panel asks a question in the meantime.
  const [edits, setEdits] = useState<Core.Settings | null>(null);
  // Who opened the page with the data of an older Core: the first setup, or the person.
  // It is null until one does, and "closed" once the person goes on without the data.
  const [older, setOlder] = useState<"setup" | "person" | "closed" | null>(null);
  useEffect(() => bridge.watchQuestion(setQuestion), [bridge]);
  // A question that lost its reason must not come back when the reason does.
  if (question != null && !Core.canAsk(question, core)) setQuestion(null);
  // Once the Core uses the changes, a later change from elsewhere must show. While a
  // save goes on, the Core can still fail to start with them and go back.
  const used = Core.readSettings(core.state);
  if (
    edits != null &&
    used != null &&
    !Core.isWaiting(core) &&
    Core.isSaved(used, edits)
  )
    setEdits({});
  // The page stays while a Core whose port is taken tries to start again. A copy that
  // failed brings it back.
  if (older == null && Core.offersOlder(core)) setOlder("setup");
  if (older != null && Core.isMoving(core)) setOlder(null);
  // Somebody else can end the setup, and the Core then has something to lose.
  const settled = core.condition === "running" && !Core.isNew(core);
  if (older === "setup" && settled) setOlder("closed");
  return (
    <Flex.Box y empty className={CSS.B("window")}>
      <TitleBar />
      {question != null ? (
        <Question key={question} question={question} close={() => setQuestion(null)} />
      ) : edits != null ? (
        <Settings edits={edits} onEdit={setEdits} close={() => setEdits(null)} />
      ) : older === "setup" || older === "person" ? (
        <Older key={older} first={older === "setup"} close={() => setOlder("closed")} />
      ) : (
        <Home
          onAsk={setQuestion}
          onOlder={() => setOlder("person")}
          onSettings={() => setEdits({})}
        />
      )}
    </Flex.Box>
  );
};
