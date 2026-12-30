// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/auth/ForgotPassword.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Docs } from "@/platform/docs";

/** Says how to get back in without a password, for a user and for an administrator. */
export const ForgotPassword = (): ReactElement => {
  const openDocs = Docs.useOpen("enterprise/users#the-root-user");
  return (
    <Dialog.Frame>
      <Dialog.Trigger variant="text" size="large" hideCaret justify="center">
        Forgot password?
      </Dialog.Trigger>
      <Dialog.Dialog className={CSS.B("forgot-password")}>
        <Flex.Box y gap="medium">
          <Text.Text level="p" flow>
            Ask an administrator of this Core to set a new password for you.
          </Text.Text>
          <Text.Text level="p" color={9} flow>
            If you set up this Core, log in as the root user,{" "}
            <Text.Code>synnax</Text.Code> by default. A new Core writes the root
            password to the <Text.Code>root-password</Text.Code> file in its data
            directory. If you lost the root password, restart the Core with a new{" "}
            <Text.Code>--password</Text.Code>.
          </Text.Text>
          <Button.Button variant="outlined" onClick={openDocs} justify="center">
            Open the root user docs
          </Button.Button>
        </Flex.Box>
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
