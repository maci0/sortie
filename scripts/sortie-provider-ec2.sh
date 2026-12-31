#!/usr/bin/env bash
# Sortie external provider for one EC2 instance per session, such as a relay (docs/backend/ec2.md).
# Install it on the launcher's PATH as sortie-provider-ec2. Needs the AWS CLI with credentials, jq,
# curl and ssh-keygen.
#
#   provision        request JSON on stdin, handle and address JSON lines on stdout
#   status HANDLE    one JSON status line
#   release HANDLE   terminate the instance and delete its security group; safe to repeat
#
# The handle is REGION:SESSION_ID. Every resource carries the tag sortie-session=SESSION_ID, so
# release finds what an interrupted provision left behind.
set -euo pipefail
shopt -s inherit_errexit
umask 077
export AWS_PAGER=''

die() { echo "$*" >&2; exit 1; }
for tool in aws jq; do
  command -v "$tool" >/dev/null || die "missing on this host: $tool"
done

region_pattern='[a-z]{2}(-[a-z]+)+-[0-9]'
session_pattern='[A-Za-z0-9_-]{1,64}'
use_region() {
  region=$1
  aws=(aws --region "$region" --output json)
}

# instances STATES prints the session's instances in these states as a JSON array, live ones first.
instances() {
  local out
  out=$("${aws[@]}" ec2 describe-instances --filters "Name=tag:sortie-session,Values=$session" "Name=instance-state-name,Values=$1")
  jq -c '[.Reservations[].Instances[]] | sort_by(.State.Name | IN("pending", "running") | not)' <<<"$out"
}

security_group() {
  local out
  out=$("${aws[@]}" ec2 describe-security-groups --filters "Name=tag:sortie-session,Values=$session" "Name=group-name,Values=sortie-$session")
  jq -r '.SecurityGroups[0].GroupId // empty' <<<"$out"
}

parse_handle() {
  [[ $1 =~ ^$region_pattern:$session_pattern$ ]] || die 'bad handle'
  use_region "${1%%:*}"
  session=${1#*:}
}

# option NAME DEFAULT PATTERN prints one option of the request.
option() {
  local value
  value=$(jq -r --arg name "$1" --arg default "$2" '.options[$name][0] // $default' <<<"$request")
  [[ $value =~ ^($3)$ ]] || die "bad --provider-opt=$1"
  printf '%s' "$value"
}

provision() {
  for tool in curl ssh-keygen; do
    command -v "$tool" >/dev/null || die "missing on this host: $tool"
  done
  request=$(cat)
  jq -e '.protocol == 1 and (.pubkey | type == "string" and test("^[a-z0-9@.-]+ [A-Za-z0-9+/=]+( [^\\n]*)?$"))
    and (.session_id | type == "string" and test("^[A-Za-z0-9_-]{1,64}$"))' <<<"$request" >/dev/null ||
    die 'unsupported request'
  local bad
  bad=$(jq -r '["region", "instance-type", "market", "max-lifetime", "udp-port", "ssh-cidr", "subnet"] as $known
    | [(.options // {}) | to_entries[] | select((.key | IN($known[]) | not) or (.value | length != 1)) | .key] | first // empty' <<<"$request")
  [[ -z $bad ]] || die "unknown or repeated --provider-opt=$bad"

  local type market lifetime port cidr subnet seconds
  session=$(jq -r .session_id <<<"$request")
  region=$(option region us-east-1 "$region_pattern")
  use_region "$region"
  type=$(option instance-type t4g.micro '[a-z0-9-]+\.[a-z0-9-]+')
  market=$(option market on-demand 'on-demand|spot')
  lifetime=$(option max-lifetime 24h '[1-9][0-9]{0,4}[mhd]')
  port=$(option udp-port 40000 '[1-9][0-9]{0,4}')
  cidr=$(option ssh-cidr '' '|([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}')
  subnet=$(option subnet '' '|subnet-[0-9a-f]{8,17}')
  ((port <= 65535)) || die 'bad --provider-opt=udp-port'
  case $lifetime in
    *m) seconds=$((${lifetime%m} * 60)) ;;
    *h) seconds=$((${lifetime%h} * 3600)) ;;
    *) seconds=$((${lifetime%d} * 86400)) ;;
  esac
  ((seconds >= 600 && seconds <= 30 * 86400)) || die '--provider-opt=max-lifetime must be 10m to 30d'

  # Prove the credentials before reporting a handle: a launch that cannot create anything
  # must not leave a session whose release fails the same way.
  "${aws[@]}" sts get-caller-identity >/dev/null || die 'the AWS CLI has no working credentials'
  if [[ -z $cidr ]]; then
    cidr=$(curl -fsS --proto '=https' --max-time 10 https://checkip.amazonaws.com) || die "could not find this host's public IPv4 address; set --provider-opt=ssh-cidr=ADDRESS/32"
    [[ $cidr =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || die "this host has no public IPv4 address; set --provider-opt=ssh-cidr=ADDRESS/32"
    cidr+=/32
  fi
  jq -cn --arg handle "$region:$session" '{handle: $handle}'

  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  local found
  found=$(instances pending,running)
  if [[ $found == '[]' ]]; then
    launch "$type" "$market" "$seconds" "$port" "$cidr" "$subnet"
  fi
  report_address
}

# find_subnet ID prints the subnet to launch in as {id, vpc}, or {} for the default VPC. Without an
# ID and a default VPC, it takes the region's only subnet that assigns public addresses.
find_subnet() {
  local out
  if [[ -n $1 ]]; then
    out=$("${aws[@]}" ec2 describe-subnets --subnet-ids "$1")
    jq -ce '.Subnets[0] | {id: .SubnetId, vpc: .VpcId}' <<<"$out"
    return
  fi
  out=$("${aws[@]}" ec2 describe-vpcs --filters Name=is-default,Values=true)
  if jq -e '.Vpcs | length > 0' <<<"$out" >/dev/null; then
    echo '{}'
    return
  fi
  out=$("${aws[@]}" ec2 describe-subnets)
  out=$(jq -c '[.Subnets[] | select(.MapPublicIpOnLaunch and .State == "available") | {id: .SubnetId, vpc: .VpcId}]' <<<"$out")
  case $(jq length <<<"$out") in
    0) die "$region has no default VPC and no subnet that assigns public addresses; create one, or set --provider-opt=subnet=ID" ;;
    1) jq -c '.[0]' <<<"$out" ;;
    *)
      out=$(jq -r 'map(.id) | join(" ")' <<<"$out")
      die "$region has no default VPC and several public subnets; set --provider-opt=subnet=ID to one of: $out" ;;
  esac
}

launch() {
  local type=$1 market=$2 seconds=$3 port=$4 cidr=$5 network subnet vpc group arch image permissions
  network=$(find_subnet "$6")
  subnet=$(jq -r '.id // empty' <<<"$network")
  vpc=$(jq -r '.vpc // empty' <<<"$network")
  echo "creating $type ($market) in $region${subnet:+, $subnet}" >&2
  arch=$("${aws[@]}" ec2 describe-instance-types --instance-types "$type")
  arch=$(jq -r '.InstanceTypes[0].ProcessorInfo.SupportedArchitectures | if index("arm64") then "arm64" else "amd64" end' <<<"$arch")
  image=$("${aws[@]}" ssm get-parameter \
    --name "/aws/service/canonical/ubuntu/server/24.04/stable/current/$arch/hvm/ebs-gp3/ami-id")
  image=$(jq -er .Parameter.Value <<<"$image")

  group=$(security_group)
  if [[ -z $group ]]; then
    local -a in_vpc=()
    if [[ -n $vpc ]]; then in_vpc=(--vpc-id "$vpc"); fi
    group=$("${aws[@]}" ec2 create-security-group "${in_vpc[@]}" --group-name "sortie-$session" --description "Sortie session $session" \
      --tag-specifications "ResourceType=security-group,Tags=[{Key=sortie-session,Value=$session}]")
    group=$(jq -er .GroupId <<<"$group")
  fi
  permissions=$(jq -cn --arg cidr "$cidr" --argjson port "$port" '[
    {IpProtocol: "tcp", FromPort: 22, ToPort: 22, IpRanges: [{CidrIp: $cidr, Description: "launcher SSH"}]},
    {IpProtocol: "udp", FromPort: $port, ToPort: $port, IpRanges: [{CidrIp: "0.0.0.0/0", Description: "workload UDP"}]}]')
  if ! "${aws[@]}" ec2 authorize-security-group-ingress --group-id "$group" --ip-permissions "$permissions" >/dev/null 2>"$tmp/error" &&
    ! grep -q 'InvalidPermission.Duplicate' "$tmp/error"; then
    cat "$tmp/error" >&2
    exit 1
  fi

  ssh-keygen -q -t ed25519 -N '' -C '' -f "$tmp/host"
  # The timer holds an absolute time, so neither a reboot nor a lost launcher extends the
  # instance's life. Powering off terminates it (InstanceInitiatedShutdownBehavior).
  jq -r --rawfile private "$tmp/host" --rawfile public "$tmp/host.pub" --argjson seconds "$seconds" '
    (now + $seconds | strftime("%Y-%m-%d %H:%M:%S UTC")) as $deadline | "#cloud-config\n" + ({
      ssh_authorized_keys: [.pubkey],
      ssh_keys: {ed25519_private: $private, ed25519_public: ($public | sub("\\s+$"; ""))},
      write_files: [
        {path: "/etc/systemd/system/sortie-lifetime.service", content: "[Service]\nType=oneshot\nExecStart=/usr/bin/systemctl poweroff\n"},
        {path: "/etc/systemd/system/sortie-lifetime.timer", content: "[Timer]\nOnCalendar=\($deadline)\nAccuracySec=1s\nPersistent=true\n[Install]\nWantedBy=timers.target\n"}],
      runcmd: [["systemctl", "daemon-reload"], ["systemctl", "enable", "--now", "sortie-lifetime.timer"]]
    } | tojson)' <<<"$request" >"$tmp/user-data"
  # The public host key travels as a tag, set in the same call: a repeated provision reads it back.
  jq -n --arg image "$image" --arg type "$type" --arg market "$market" --arg session "$session" --arg group "$group" --arg subnet "$subnet" \
    --rawfile data "$tmp/user-data" --rawfile public "$tmp/host.pub" '
    [{Key: "sortie-session", Value: $session}, {Key: "Name", Value: "sortie-\($session)"}] as $tags | {
      ImageId: $image, InstanceType: $type, MinCount: 1, MaxCount: 1, ClientToken: $session, UserData: $data,
      InstanceInitiatedShutdownBehavior: "terminate",
      MetadataOptions: {HttpTokens: "required", HttpPutResponseHopLimit: 1},
      NetworkInterfaces: [{DeviceIndex: 0, AssociatePublicIpAddress: true, DeleteOnTermination: true, Groups: [$group]}
        + (if $subnet == "" then {} else {SubnetId: $subnet} end)],
      BlockDeviceMappings: [{DeviceName: "/dev/sda1", Ebs: {VolumeSize: 8, VolumeType: "gp3", DeleteOnTermination: true}}],
      TagSpecifications: [
        {ResourceType: "instance", Tags: ($tags + [{Key: "sortie-host-key", Value: ($public | sub("\\s+$"; ""))}])},
        {ResourceType: "volume", Tags: $tags}]
    }
    # Unlimited credits, the default on T instances, bill CPU above the baseline.
    + (if $type | startswith("t") then {CreditSpecification: {CpuCredits: "standard"}} else {} end)
    + (if $market == "spot" then {InstanceMarketOptions: {MarketType: "spot",
        SpotOptions: {SpotInstanceType: "one-time", InstanceInterruptionBehavior: "terminate"}}} else {} end)' >"$tmp/run.json"
  # A mismatch means an earlier call with this token did create the instance.
  if ! "${aws[@]}" ec2 run-instances --cli-input-json "file://$tmp/run.json" >/dev/null 2>"$tmp/error" &&
    ! grep -q 'IdempotentParameterMismatch' "$tmp/error"; then
    cat "$tmp/error" >&2
    exit 1
  fi
}

report_address() {
  local found state reason
  for _ in {1..60}; do
    # A new instance may be missing from the first listings.
    found=$(instances pending,running,shutting-down,terminated)
    state=$(jq -r '.[0].State.Name // empty' <<<"$found")
    case $state in
      shutting-down | terminated)
        reason=$(jq -r '.[0].StateReason.Message // "no reason given"' <<<"$found")
        die "the instance ended during launch: $reason" ;;
      running)
        if jq -ce --arg handle "$region:$session" '.[0] | select(.PublicIpAddress) | {handle: $handle, addr: "\(.PublicIpAddress):22", user: "ubuntu",
          host_key: ([.Tags[] | select(.Key == "sortie-host-key") | .Value] | first)}' <<<"$found"; then
          return
        fi ;;
      *) ;;
    esac
    sleep 3
  done
  die 'the instance got no public address; check its subnet'
}

status() {
  local found
  found=$(instances pending,running)
  if [[ $found == '[]' ]]; then echo '{"status":"stopped"}'; else echo '{"status":"running"}'; fi
}

# The security group cannot be deleted while an instance uses it, so its deletion proves the
# instance is gone, even one that was missing from an earlier listing.
release() {
  local found group error absent=0
  local -a ids
  for _ in {1..110}; do
    found=$(instances pending,running,stopping,stopped)
    found=$(jq -r '.[].InstanceId' <<<"$found")
    ids=()
    if [[ -n $found ]]; then mapfile -t ids <<<"$found"; fi
    if ((${#ids[@]})); then "${aws[@]}" ec2 terminate-instances --instance-ids "${ids[@]}" >/dev/null; fi
    group=$(security_group)
    if [[ -n $group ]]; then
      absent=0
      if error=$("${aws[@]}" ec2 delete-security-group --group-id "$group" 2>&1 >/dev/null); then return; fi
      case $error in
        *DependencyViolation* | *InvalidGroup.InUse*) ;;
        *InvalidGroup.NotFound*) return ;;
        *) die "$error" ;;
      esac
    elif ((${#ids[@]} == 0)); then
      absent=$((absent + 1))
      if ((absent == 2)); then return; fi
    fi
    sleep 5
  done
  die 'the instance is still shutting down; run the removal again'
}

case ${1:-}:$# in
  provision:1) provision ;;
  status:2) parse_handle "$2"; status ;;
  release:2) parse_handle "$2"; release ;;
  *) die 'usage: sortie-provider-ec2 provision | status HANDLE | release HANDLE' ;;
esac
