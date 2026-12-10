# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# The control host: one instance that is always on, with many GitHub runners for the
# short jobs that relay events, gate reviews, and label pull requests. The scaler does
# not manage it, so these jobs never wait for a GitHub-hosted runner or a boot. Its
# runners carry only the `control` label, in the control-runners group. Each runner
# takes one job, and root registers it again before the next (control_provision.sh).
#
# Root registers the runners as the `synnax-control-runners` GitHub App, made for this
# host alone. It exists: App ID 6121278, installation ID 190576731 on the organization.
# Its only permission is the organization permission "Self-hosted runners": read and
# write. After `terraform apply`, put its key in the secret, then run
# `control.sh start`. The secret's value is
#   {"app_id": "6121278", "installation_id": "190576731",
#    "private_key": "<the .pem file's text>"}
# Put it with `aws secretsmanager put-secret-value --secret-id
# synnax-control-runner/github-app --secret-string file://app.json`.

# Each of the control_runners slots runs checkout and setup, which use CPU: size the
# host by vCPU, not by memory.
variable "control_instance_type" {
  type    = string
  default = "c7a.2xlarge"
}

# Each runner runs one job at a time. An idle runner uses about 80 MiB. A merge group's
# Fail fast job and integration turn gate each hold a runner while they wait, so leave
# room for two per group.
variable "control_runners" {
  description = "Runners on the control host"
  type        = number
  default     = 64
  validation {
    condition = (
      var.control_runners > 0 && floor(var.control_runners) == var.control_runners
    )
    error_message = "The runner count is a positive whole number."
  }
}

data "aws_ssm_parameter" "ubuntu" {
  name = join("/", [
    "/aws/service/canonical/ubuntu/server/24.04/stable/current",
    "amd64/hvm/ebs-gp3/ami-id",
  ])
}

data "aws_vpc" "default" {
  default = true
}

data "aws_subnets" "control" {
  filter {
    name   = "vpc-id"
    values = [data.aws_vpc.default.id]
  }
  filter {
    name   = "default-for-az"
    values = ["true"]
  }
  filter {
    name   = "availability-zone"
    values = ["${var.region}a"]
  }
}

resource "aws_security_group" "control" {
  name        = "synnax-control-runner"
  description = "Control runner host: egress only, reached through SSM"
  vpc_id      = data.aws_vpc.default.id
  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_iam_role" "control" {
  name               = "synnax-control-runner"
  assume_role_policy = local.ec2_trust
}

resource "aws_iam_role_policy_attachment" "control_ssm" {
  role       = aws_iam_role.control.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"
}

# The host blocks the metadata service for jobs. If that block fails, this keeps every
# parameter, such as the fleet secrets under /runners, out of reach.
resource "aws_iam_role_policy" "control_deny_secrets" {
  name = "DenyRunnerSecrets"
  role = aws_iam_role.control.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid    = "DenyRunnerSecrets"
      Effect = "Deny"
      Action = [
        "ssm:GetParameter",
        "ssm:GetParameters",
        "ssm:GetParametersByPath",
        "ssm:GetParameterHistory",
      ]
      Resource = "*"
    }]
  })
}

resource "aws_secretsmanager_secret" "control_app" {
  name        = "synnax-control-runner/github-app"
  description = "GitHub App that registers the control host's runners"
}

# No principal but the control role may read the value, whatever its own policies say.
resource "aws_secretsmanager_secret_policy" "control_app" {
  secret_arn = aws_secretsmanager_secret.control_app.arn
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "OnlyTheControlHostReads"
      Effect    = "Deny"
      Principal = "*"
      Action    = "secretsmanager:GetSecretValue"
      Resource  = "*"
      Condition = {
        ArnNotEquals = { "aws:PrincipalArn" = aws_iam_role.control.arn }
      }
    }]
  })
}

resource "aws_iam_role_policy" "control_app" {
  name = "ReadControlApp"
  role = aws_iam_role.control.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = "secretsmanager:GetSecretValue"
      Resource = aws_secretsmanager_secret.control_app.arn
    }]
  })
}

resource "aws_iam_role_policies_exclusive" "control" {
  role_name = aws_iam_role.control.name
  policy_names = [
    aws_iam_role_policy.control_deny_secrets.name,
    aws_iam_role_policy.control_app.name,
  ]
}

resource "aws_iam_role_policy_attachments_exclusive" "control" {
  role_name   = aws_iam_role.control.name
  policy_arns = [aws_iam_role_policy_attachment.control_ssm.policy_arn]
}

resource "aws_iam_instance_profile" "control" {
  name = "synnax-control-runner"
  role = aws_iam_role.control.name
}

# No RunnerOS or project tag: the fleet controller and the seat tools must not start,
# stop, or run commands on this host.
resource "aws_instance" "control" {
  ami                    = data.aws_ssm_parameter.ubuntu.value
  instance_type          = var.control_instance_type
  subnet_id              = data.aws_subnets.control.ids[0]
  vpc_security_group_ids = [aws_security_group.control.id]
  iam_instance_profile   = aws_iam_instance_profile.control.name
  user_data              = file("${path.module}/control_provision.sh")
  dynamic "credit_specification" {
    for_each = startswith(var.control_instance_type, "t") ? [1] : []
    content {
      cpu_credits = "unlimited"
    }
  }
  root_block_device {
    volume_type = "gp3"
    volume_size = 100
    encrypted   = true
  }
  metadata_options {
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
  }
  tags = {
    Name    = "synnax-control-runner"
    owner   = "runners"
    pool    = "control"
    runners = var.control_runners
  }
  # Replace the host on purpose with `terraform apply -replace`, then run
  # `control.sh start` again.
  lifecycle {
    ignore_changes = [ami, user_data]
  }
}

output "control_instance_id" {
  value = aws_instance.control.id
}
