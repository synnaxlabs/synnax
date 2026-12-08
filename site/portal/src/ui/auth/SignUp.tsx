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
import { Form } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import { deep } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";
import * as z from "zod";

import type { Invited } from "@/server/invitation";
import { Card } from "@/ui/auth/Card";
import { Fields } from "@/ui/auth/Fields";
import { OAuth } from "@/ui/auth/OAuth";
import { withTarget } from "@/ui/auth/redirect";
import { ReleaseNotes } from "@/ui/auth/ReleaseNotes";
import { start } from "@/ui/auth/session";
import { useClerk } from "@/ui/clerk";
import { useAction } from "@/ui/useAction";

const path = deep.path<z.infer<typeof schema>>();

const codePath = deep.path<z.infer<typeof codeSchema>>();

const schema = z.object({
  firstName: z.string().trim().min(1, "Enter your first name"),
  lastName: z.string().trim().min(1, "Enter your last name"),
  email: z.email("Enter your email address"),
  password: z.string().min(8, "Use at least 8 characters"),
});

const codeSchema = z.object({ code: z.string().trim().min(1, "Enter the code") });

type Step = "details" | "verify";

export interface SignUpProps {
  /** target is where to land after signing up. */
  target: string;
  /**
   * invited is the team invitation the visitor came to accept, or null for none. Its
   * address fills the email field and cannot change.
   */
  invited: Invited | null;
}

/** SignUp creates an account with email and password, Google, or Microsoft. */
export const SignUp = ({ target, invited }: SignUpProps): ReactElement => {
  const clerk = useClerk();
  const [step, setStep] = useState<Step>("details");
  const [oauthError, setOAuthError] = useState<string | null>(null);
  const methods = Form.use({
    values: {
      firstName: "",
      lastName: "",
      email: invited?.invitation.email ?? "",
      password: "",
    },
    schema,
  });
  const codeMethods = Form.use({ values: { code: "" }, schema: codeSchema });

  const create = useAction(async () => {
    if (clerk?.client == null || !methods.validate()) return;
    const { firstName, lastName, email, password } = methods.value();
    await clerk.client.signUp.create({
      firstName,
      lastName,
      emailAddress: email,
      password,
    });
    await clerk.client.signUp.prepareEmailAddressVerification({
      strategy: "email_code",
    });
    setStep("verify");
  });

  const verify = useAction(async () => {
    if (clerk?.client == null || !codeMethods.validate()) return;
    const res = await clerk.client.signUp.attemptEmailAddressVerification({
      code: codeMethods.value().code,
    });
    if (res.status !== "complete") throw new Error("That code did not work");
    await start(clerk, res.createdSessionId, target);
  });

  if (step === "verify")
    return (
      <Card
        title="Check your email"
        description={`We sent a code to ${methods.value().email}`}
        error={verify.error}
      >
        <Form.Form<typeof codeSchema> {...codeMethods}>
          <Fields onSubmit={verify.run} disabled={verify.loading}>
            <Form.TextField
              path={codePath.code}
              label="Code"
              required={false}
              padHelpText={false}
              inputProps={{ autoFocus: true, autoComplete: "one-time-code" }}
            />
            <Button.Button
              type="submit"
              variant="filled"
              size="large"
              full="x"
              justify="center"
              status={verify.loading ? "loading" : undefined}
            >
              Verify
            </Button.Button>
          </Fields>
        </Form.Form>
      </Card>
    );

  return (
    <Card
      title="Create an account"
      description={
        invited == null
          ? "Activate machines and manage licenses"
          : `Join ${invited.team.name} on Synnax`
      }
      error={create.error ?? oauthError}
      footer={
        <>
          <ReleaseNotes />
          <Text.Text level="small" color={9}>
            Already have an account?{" "}
            <Text.Text
              el="a"
              level="small"
              variant="link"
              href={withTarget("/login", target)}
            >
              Log in
            </Text.Text>
          </Text.Text>
        </>
      }
    >
      <OAuth mode="sign-up" target={target} onError={setOAuthError} />
      <Form.Form<typeof schema> {...methods}>
        <Fields onSubmit={create.run} disabled={clerk == null || create.loading}>
          <Names />
          <Form.TextField
            path={path.email}
            label="Email"
            required={false}
            padHelpText={false}
            inputProps={{
              type: "email",
              autoComplete: "username",
              // Password managers skip a disabled field.
              readOnly: invited != null,
            }}
          />
          <Password />
          <div id="clerk-captcha" />
          <Button.Button
            type="submit"
            variant="filled"
            size="large"
            full="x"
            justify="center"
            disabled={clerk == null}
            status={create.loading ? "loading" : undefined}
          >
            Create account
          </Button.Button>
        </Fields>
      </Form.Form>
    </Card>
  );
};

const Names = (): ReactElement => (
  <Flex.Box x gap="medium">
    <Form.TextField
      path={path.firstName}
      label="First name"
      required={false}
      padHelpText={false}
      grow
      inputProps={{ autoComplete: "given-name", autoFocus: true }}
    />
    <Form.TextField
      path={path.lastName}
      label="Last name"
      required={false}
      padHelpText={false}
      grow
      inputProps={{ autoComplete: "family-name" }}
    />
  </Flex.Box>
);

const Password = (): ReactElement => (
  <Form.TextField
    path={path.password}
    label="Password"
    required={false}
    padHelpText={false}
    inputProps={{ type: "password", autoComplete: "new-password" }}
  />
);
