# EC2 provider

`scripts/sortie-provider-ec2.sh` is an [external provider](provider.md) that starts one Ubuntu 24.04 EC2 instance per session. It was written for the [relay](../profiles/relay.md) and runs any profile.

## Set up

Install bash 5 (stock macOS has 3.2), the AWS CLI, `jq`, `curl` and `ssh-keygen` on the launcher, then put the script on `PATH`:

```sh
install -m 755 scripts/sortie-provider-ec2.sh ~/.local/bin/sortie-provider-ec2
aws sts get-caller-identity
sortie run --backend=provider --provider=ec2 -d --name relay relay
```

The provider uses the AWS CLI's own credentials (`aws configure` or `AWS_PROFILE`). Never pass them as `--provider-opt`.

## Options

| `--provider-opt` | Default | Meaning |
| --- | --- | --- |
| `region` | `us-east-1` | Closest to the Grok VMs measured so far |
| `instance-type` | `t4g.micro` | Any current x86_64 or arm64 type |
| `market` | `on-demand` | `spot` costs less, but EC2 can end the instance at any time |
| `max-lifetime` | `24h` | 10m to 30d (`m`, `h` or `d`). The instance terminates itself at that time |
| `udp-port` | `40000` | UDP port open to every address |
| `ssh-cidr` | this host's address | IPv4 range allowed to connect over SSH |
| `subnet` | see below | ID of a subnet with a route to an internet gateway |

Without `subnet`, the instance goes into the region's default VPC. If there is none, it goes into the only subnet that assigns public addresses; with several, the launch stops and lists them. In a VPC you already use, check what its other machines accept from the instance's private address.

SSH admits only the address the launcher had at launch. If yours changes, set `ssh-cidr` to a range that covers it.

## Costs and cleanup

An instance is billed for compute, its public IPv4 address, an 8 GiB disk and traffic. T instances run with standard CPU credits: they [start with none](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/burstable-performance-instances-standard-mode-concepts.html) and slow down to their CPU baseline instead of billing for more. Choose another type for sustained traffic: a [relay on `c8gn.medium`](../labs/grok-relay-and-userspace.md#wireguard-hub-peer-relay-and-turn) held 1 Gbps where `t4g.micro` fell to about 120 Mbps. Relayed traffic between Grok VMs costs $0.02 per GB in `us-east-1`, more than the instance at high rates.

`sortie rm` terminates the instance and deletes its security group. Three limits protect against a forgotten one:

- `max-lifetime` is a timer on the instance with a fixed end time. It works without the launcher, but only once the instance has booted normally. The session and its security group remain: remove them with `sortie rm --force`.
- Every resource carries the tag `sortie-session`. To list what still runs:

```sh
aws ec2 describe-instances --region us-east-1 --filters Name=tag-key,Values=sortie-session \
  Name=instance-state-name,Values=pending,running --query 'Reservations[].Instances[].[InstanceId,LaunchTime]'
```

- An [AWS budget](https://docs.aws.amazon.com/cost-management/latest/userguide/budgets-managing-costs.html) alerts on spending that neither catches.

## Permissions

This policy covers the calls the script makes. A launch and `sortie rm` passed with it on a live account:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "ec2:DescribeInstances", "ec2:DescribeInstanceTypes", "ec2:DescribeSecurityGroups",
        "ec2:DescribeVpcs", "ec2:DescribeSubnets",
        "ec2:RunInstances", "ec2:CreateSecurityGroup", "ssm:GetParameter"
      ],
      "Resource": "*",
      "Condition": {"StringEquals": {"aws:RequestedRegion": "us-east-1"}}
    },
    {
      "Effect": "Allow",
      "Action": "ec2:CreateTags",
      "Resource": "*",
      "Condition": {"StringEquals": {"ec2:CreateAction": ["RunInstances", "CreateSecurityGroup"]}}
    },
    {
      "Effect": "Allow",
      "Action": ["ec2:TerminateInstances", "ec2:AuthorizeSecurityGroupIngress", "ec2:DeleteSecurityGroup"],
      "Resource": "*",
      "Condition": {"Null": {"aws:ResourceTag/sortie-session": "false"}}
    }
  ]
}
```

An account's first spot launch also needs `iam:CreateServiceLinkedRole` for `spot.amazonaws.com`.

## Verification

On 2026-12-25 on-demand and spot launches in `us-east-1` came up with the lifetime timer armed, and `sortie rm` left no instance or security group. The account had no default VPC. An instance with `max-lifetime=10m` terminated itself within 36 seconds of its end time. [Measurements](../labs/grok-relay-and-userspace.md#automated-ec2-relay-and-compose-verification). The script was rebuilt on 2026-12-31 and has since run only against fakes (`TestEC2*`).

## Security

The instance's SSH host key is made on the launcher and sent in the user data, which any process on the instance can read. Sortie pins its public half. The metadata service accepts only version 2 requests and the instance has no IAM role.
