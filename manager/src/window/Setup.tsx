// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { type ReactElement, useState } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";

/**
 * Takes the first password of a Core that still has the one that it made itself, or the
 * one that each older Core started with. The person can keep the second one.
 */
export const Setup = (): ReactElement => {
  const core = Native.useCore();
  const [password, setPassword] = useState("");
  const [shown, setShown] = useState(false);
  const refused = !auth.password.plaintextZ.safeParse({ password }).success;
  const shared = Core.isPasswordShared(core);
  const toggle = shown ? "Hide password" : "Show password";
  // The state above names the user, unless a full disk takes its place.
  const label = Core.isDiskFull(core)
    ? `New password for the user ${core.state?.setup?.username}`
    : "New password";
  return (
    // Enter in the field clicks the button.
    <form
      className={CSS.BE("window", "setup")}
      onSubmit={(e) => {
        e.preventDefault();
      }}
    >
      <Input.Item
        label={label}
        helpText="Use 15 to 256 characters"
        className={CSS.BE("window", "password")}
      >
        <Input.Text
          type={shown ? "text" : "password"}
          autoComplete="new-password"
          value={password}
          onChange={setPassword}
          disabled={Core.isWaiting(core)}
          autoFocus
          full="x"
        >
          <Button.Button
            type="button"
            tooltip={toggle}
            aria-label={toggle}
            onClick={() => setShown(!shown)}
          >
            {shown ? <Icon.Hidden /> : <Icon.Visible />}
          </Button.Button>
        </Input.Text>
      </Input.Item>
      <Flex.Box x gap="medium" justify="center">
        {shared && (
          <Change.Button type="button" change={{ type: "keep_password" }}>
            Keep the current password
          </Change.Button>
        )}
        <Change.Button
          type="submit"
          change={{ type: "setup" }}
          password={password}
          variant="filled"
          disabled={refused}
        >
          {shared ? "Set password" : "Finish setup"}
        </Change.Button>
      </Flex.Box>
    </form>
  );
};
