# Lets Check - Runners ask the box whether the runner scaler is off. The role runs only
# this document, which prints one line and never the Core's password.

resource "aws_ssm_document" "scaler_check" {
  name            = "synnax-runner-scaler-check"
  document_type   = "Command"
  document_format = "YAML"
  content = yamlencode({
    schemaVersion = "2.2"
    description   = "Prints how long the runner scaler has been off"
    mainSteps = [{
      action = "aws:runPowerShellScript"
      name   = "check"
      inputs = {
        timeoutSeconds = "120"
        # The paths and arguments of the controller in deploy.ps1.
        runCommand = [
          "$Dir = 'C:\\Users\\Administrator\\Desktop\\runner_telemetry'",
          "$Cert = 'C:\\ProgramData\\Synnax\\certs\\ca.crt'",
          "& 'C:\\Program Files\\Python313\\Scripts\\uv.exe' run --project $Dir `",
          "    --locked --no-dev (Join-Path $Dir 'scaler_check.py') `",
          "    --username controller --secure --ca-cert $Cert",
          "exit $LASTEXITCODE",
        ]
      }
    }]
  })
}

data "aws_iam_openid_connect_provider" "github" {
  url = "https://token.actions.githubusercontent.com"
}

resource "aws_iam_role" "scaler_check" {
  name = "synnax-runner-scaler-check"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = data.aws_iam_openid_connect_provider.github.arn }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = {
        # Only workflow runs on main, such as the schedule, may assume it.
        StringEquals = {
          "token.actions.githubusercontent.com:aud" = "sts.amazonaws.com"
          "token.actions.githubusercontent.com:sub" = join(":", [
            "repo", var.repository, "ref", "refs/heads/main",
          ])
        }
      }
    }]
  })
}

resource "aws_iam_role_policy" "scaler_check" {
  name = "CheckScaler"
  role = aws_iam_role.scaler_check.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect = "Allow"
        Action = "ssm:SendCommand"
        Resource = [
          aws_ssm_document.scaler_check.arn,
          "arn:aws:ec2:${var.region}:${local.account}:instance/${var.sandbox_instance}",
        ]
      },
      {
        Effect   = "Allow"
        Action   = "ssm:GetCommandInvocation"
        Resource = "*"
      },
    ]
  })
}

resource "aws_iam_role_policies_exclusive" "scaler_check" {
  role_name    = aws_iam_role.scaler_check.name
  policy_names = [aws_iam_role_policy.scaler_check.name]
}

output "scaler_check_role_arn" {
  value = aws_iam_role.scaler_check.arn
}
