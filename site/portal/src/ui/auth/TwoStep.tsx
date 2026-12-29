// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Text } from "@synnaxlabs/lyra/text";
import { type ReactElement, useState } from "react";

import { Card } from "@/ui/auth/Card";
import { CodeForm, useCodeForm } from "@/ui/auth/Code";
import { secondFactor } from "@/ui/auth/secondFactor";
import { start } from "@/ui/auth/session";
import { type Clerk, useClerk } from "@/ui/clerk";
import { useAction } from "@/ui/useAction";

type SignIn = NonNullable<Clerk["client"]>["signIn"];

export interface TwoStep {
  /** proceed finishes a sign-in, or moves to the second step Clerk asks for. */
  proceed: (clerk: Clerk, res: SignIn) => Promise<void>;
  /** card asks for the second step, or is null while Clerk has not asked for one. */
  card: ReactElement | null;
}

/** useTwoStep finishes a sign-in and sends the user to `target`. */
export const useTwoStep = (target: string): TwoStep => {
  const clerk = useClerk();
  const [factor, setFactor] = useState<secondFactor.CodeFactor | null>(null);
  const [backup, setBackup] = useState<secondFactor.CodeFactor | null>(null);
  const codeMethods = useCodeForm();
  // The card shows only the error of the action that ran last.
  const [last, setLast] = useState<"send" | "verify" | null>(null);

  // A failed send must not throw out of proceed: after a password reset, the first
  // factor is spent, so the user can only go forward from the card.
  const sendAction = useAction(
    async (signIn: SignIn, next: secondFactor.CodeFactor) => {
      await secondFactor.prepare(signIn, next);
    },
  );
  const send = (signIn: SignIn, next: secondFactor.CodeFactor): void => {
    setLast("send");
    sendAction.run(signIn, next);
  };

  const proceed = async (loaded: Clerk, res: SignIn): Promise<void> => {
    if (res.status === "complete")
      return await start(loaded, res.createdSessionId, target);
    if (res.status === "needs_second_factor" || res.status === "needs_client_trust") {
      const next = secondFactor.choose(res.supportedSecondFactors);
      if (next == null)
        throw new Error("This account needs a step the portal cannot do");
      setFactor(next);
      setBackup(secondFactor.backupCode(res.supportedSecondFactors));
      send(res, next);
      return;
    }
    throw new Error(`Login needs ${res.status ?? "another step"}`);
  };

  const verifyAction = useAction(async () => {
    if (clerk?.client == null || factor == null || !codeMethods.validate()) return;
    const res = await clerk.client.signIn.attemptSecondFactor({
      strategy: factor.strategy,
      code: codeMethods.value().code,
    });
    if (res.status === "complete")
      return await start(clerk, res.createdSessionId, target);
    throw new Error("That code did not work");
  });

  const verify = {
    ...verifyAction,
    run: (): void => {
      setLast("verify");
      verifyAction.run();
    },
  };

  const resend = (): void => {
    if (clerk?.client == null || factor == null) return;
    send(clerk.client.signIn, factor);
  };

  const chooseBackup = (): void => {
    setLast(null);
    setFactor(backup);
  };

  const error =
    last === "send" ? sendAction.error : last === "verify" ? verifyAction.error : null;

  const card =
    factor == null ? null : (
      <Card
        title="Two-step verification"
        description={secondFactor.prompt(factor)}
        error={error}
        footer={
          <>
            {(factor.strategy === "phone_code" || factor.strategy === "email_code") && (
              <Text.Text
                el="button"
                level="small"
                variant="link"
                className="portal-link"
                disabled={sendAction.loading}
                onClick={resend}
              >
                Send a new code
              </Text.Text>
            )}
            {backup != null && factor !== backup && (
              <Text.Text
                el="button"
                level="small"
                variant="link"
                className="portal-link"
                onClick={chooseBackup}
              >
                Use a backup code
              </Text.Text>
            )}
          </>
        }
      >
        <CodeForm methods={codeMethods} verify={verify} />
      </Card>
    );

  return { proceed, card };
};
