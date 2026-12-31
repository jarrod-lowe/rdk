#!/usr/bin/env bash
# zones-world.sh <directory> <the arguments of aws...>: a small AWS with zones and the stacks that make them, which
# remembers between runs. zones.json is a list of {id, name, tags}, and stacks.json an object of stacks as
# describe-stacks has them, by "<region> <name>".
set -euo pipefail
world=$1
shift
option() {
  local name=$1
  shift
  while [ $# -gt 1 ]; do
    if [ "$1" = "$name" ]; then
      printf '%s' "$2"
      return
    fi
    shift
  done
}
zones=$world/zones.json stacks=$world/stacks.json
[ -e "$zones" ] || echo '[]' >"$zones"
[ -e "$stacks" ] || echo '{}' >"$stacks"
save() {
  cat >"$1.new"
  mv "$1.new" "$1"
}
region=$(option --region "$@")
service="$1 $2"
stack=$(option --stack-name "$@")
case $stack in arn:*) stack=$(printf '%s' "$stack" | cut -d/ -f2) ;; esac
key="$region $stack"
id=$(option --id "$@")$(option --resource-id "$@")
query=$(option --query "$@")
missing() {
  echo "An error occurred (ValidationError) when calling the DescribeStacks operation: Stack with id $stack does not exist" >&2
  exit 254
}
tags_of() { # of create-stack and update-stack, in either form
  case $1 in
    file://*) cat "${1#file://}" ;;
    *) jq -n --arg t "$1" '$t | capture("^Key=(?<Key>[^,]+),Value=(?<Value>.+)$") | [.]' ;;
  esac
}
case $service in
  "route53 list-hosted-zones-by-name") jq --arg n "$(option --dns-name "$@")" '{HostedZones: [.[] | select(.name >= $n) | {Id: ("/hostedzone/" + .id), Name: (.name + "."), Config: {PrivateZone: false}}]}' "$zones" ;;
  "route53 get-hosted-zone")
    if [ -n "$query" ]; then
      jq -r --arg i "$id" '.[] | select(.id == $i) | .name + "."' "$zones"
    else
      jq --arg i "$id" '.[] | select(.id == $i) | {HostedZone: {Name: (.name + "."), Config: {PrivateZone: false}}, DelegationSet: {NameServers: ["ns-1.example.org", "ns-2.example.org"]}}' "$zones"
    fi
    ;;
  "route53 list-tags-for-resource") jq --arg i "$id" '.[] | select(.id == $i) | {ResourceTagSet: {ResourceId: $i, Tags: [.tags | to_entries[] | {Key: .key, Value: .value}]}}' "$zones" ;;
  "route53 change-tags-for-resource") jq --arg i "$id" --argjson add "$(option --add-tags "$@")" 'map(if .id == $i then .tags += ($add | map({key: .Key, value: .Value}) | from_entries) else . end)' "$zones" | save "$zones" ;;
  "route53 list-resource-record-sets") echo '{"ResourceRecordSets": []}' ;;
  "resourcegroupstaggingapi get-resources") jq '{ResourceTagMappingList: [.[] | select(.tags["rdk:project"] == "acme" and .tags["rdk:zone-stack"] != null) | {ResourceARN: ("arn:aws:route53:::hostedzone/" + .id)}]}' "$zones" ;;
  "cloudformation describe-stacks")
    jq -e --arg k "$key" 'has($k)' "$stacks" >/dev/null || missing
    # shellcheck disable=SC2016 # it is jq's
    case $query in
      "") jq --arg k "$key" '{Stacks: [.[$k]]}' "$stacks" ;;
      'Stacks[0].StackStatus') jq -r --arg k "$key" '.[$k].StackStatus' "$stacks" ;;
      'Stacks[0].StackId') jq -r --arg k "$key" '.[$k].StackId' "$stacks" ;;
      *StackId*) jq -r --arg k "$key" '.[$k] | tojson' "$stacks" ;;
      *"'ZoneId'"*) jq -r --arg k "$key" '.[$k].Outputs[] | select(.OutputKey == "ZoneId") | .OutputValue' "$stacks" ;;
      *) echo "zones-world: $query" >&2 && exit 9 ;;
    esac
    ;;
  "cloudformation create-stack")
    file=$(option --parameters "$@")
    name=$(jq -r '.[] | select(.ParameterKey == "Domain") | .ParameterValue' "${file#file://}")
    project=$(jq -r '.[] | select(.ParameterKey == "Project") | .ParameterValue' "${file#file://}")
    grep -q 'Value: "1"' "$(option --template-body "$@" | sed 's,^file://,,')"
    new=ZMADE$(jq length "$zones")
    arn=arn:aws:cloudformation:$region:111111111111:stack/$stack/0a-1b
    printf '{"StackId": "%s"}\n' "$arn"
    [ ! -e "$world/fail" ] || exit 0
    jq --arg i "$new" --arg n "$name" --arg p "$project" --arg a "$arn" '. + [{id: $i, name: $n, tags: {"rdk:project": $p, "rdk:zone-stack": $a}}]' "$zones" | save "$zones"
    jq --arg k "$key" --arg i "$new" --arg a "$arn" --slurpfile p "${file#file://}" --argjson t "$(tags_of "$(option --tags "$@")")" \
      '.[$k] = {StackId: $a, StackStatus: "CREATE_COMPLETE", Parameters: $p[0], Tags: $t, Outputs: [{OutputKey: "ZoneId", OutputValue: $i}, {OutputKey: "ZoneVersion", OutputValue: "1"}]}' "$stacks" | save "$stacks"
    ;;
  "cloudformation update-stack")
    parameters=$(option --parameters "$@")
    version=1 # the template of this rdk
    case " $* " in *" --use-previous-template "*) version='' ;; esac
    # shellcheck disable=SC2016 # it is jq's
    jq --arg k "$key" --argjson t "$(tags_of "$(option --tags "$@")")" --slurpfile p "${parameters#file://}" --arg v "$version" \
      '.[$k] |= ((.Parameters | map({key: .ParameterKey, value: .ParameterValue}) | from_entries) as $old
        | .Parameters = [$p[0][] | if .UsePreviousValue then {ParameterKey, ParameterValue: $old[.ParameterKey]} else . end]
        | .Tags = $t | .StackStatus = "UPDATE_COMPLETE"
        | if $v == "" then . else (.Outputs[] | select(.OutputKey == "ZoneVersion")).OutputValue = $v end)' "$stacks" | save "$stacks"
    ;;
  "cloudformation update-termination-protection") jq --arg k "$key" '.[$k].EnableTerminationProtection = true' "$stacks" | save "$stacks" ;;
  "cloudformation wait") jq -e --arg k "$key" 'has($k)' "$stacks" >/dev/null || { echo "Waiter StackCreateComplete failed" >&2 && exit 255; } ;;
  *) echo "zones-world: $*" >&2 && exit 9 ;;
esac
