package bootstrap

import (
	_ "embed"
	"strconv"
	"strings"
)

// zoneTemplate is the stack of one zone that bootstrap.sh makes (DD-77). The script holds it, as
// it is short, and is the only thing that deploys it.
//
//go:embed static/dns-zone.yaml
var zoneTemplate string

// ZoneVersion is the version of zoneTemplate: its ZoneVersion output. bootstrap.sh updates a stack
// that has an older one, and leaves a newer one alone. Raise it, here and there, with each change.
const ZoneVersion = 1

// TagZoneStack is the tag of a zone that rdk made, with the ARN of its stack. Its Region is in that.
const TagZoneStack = "rdk:zone-stack"

// scriptManaged is what bootstrap.sh does for the zones that it makes itself.
func scriptManaged() string {
	return strings.NewReplacer("@ZONE_TEMPLATE@\n", zoneTemplate, "@ZONE_VERSION@", strconv.Itoa(ZoneVersion),
		"@TAG_PROJECT@", TagProject, "@TAG_STACK@", TagZoneStack).Replace(managedSource)
}

const managedSource = `
# Zones that this script makes (dns_zones with the type managed). Each has a stack of its own, as
# the environments of the project share it and it outlives them all. Nothing here deletes one.
ZONE_VERSION=@ZONE_VERSION@
read -r -d '' ZONE_TEMPLATE <<'YAML' || true
@ZONE_TEMPLATE@
YAML

# ask_above NAME: as ask_dns for the name servers (NS) of a name, but it asks the servers of the zone
# above, which decide. Others remember for a while that there were none.
ask_above() {
  local above=$1 servers server out
  while :; do
    case $above in
      *.*) above=${above#*.} ;;
      *) break ;;
    esac
    ask_dns "$above" NS
    [ "$DNS_ASKED" = yes ] || return 0
    [ -z "$DNS_ANSWER" ] || break
  done
  servers=$DNS_ANSWER
  for server in $servers; do
    case $server in
      *[!a-z0-9.-]*) continue ;;
    esac
    out=$(dig +noall +comments +answer +authority +norecurse +time=3 +tries=1 "@$server" "$1." NS 2>/dev/null) || continue
    case $out in
      *"status: NOERROR"* | *"status: NXDOMAIN"*) ;;
      *) continue ;;
    esac
    DNS_ANSWER=$(printf '%s\n' "$out" | awk -v name="$1." '!/^;/ && tolower($1) == name && $4 == "NS" { sub(/\.$/, "", $5); print tolower($5) }' | LC_ALL=C sort -u)
    return 0
  done
  # Some networks let nobody ask other servers than their own.
  ask_dns "$1" NS
}

# MANAGED has a line for each zone of the type managed: the domain, the Region and the name of its
# stack, the zone's id, and what to do: make, update, tag or nothing. The id of one that is still to be
# made stands for it until then, and NEW_ZONES (domain and id) has those.
MANAGED=()

# zone_stack DOMAIN: prints the name of its stack. The end tells a.b-c from a-b.c.
zone_stack() {
  local name end
  name=$(printf '%s' "$1" | tr . - | cut -c 1-40) || return 1
  end=$(printf '%s' "$1" | sha256) || return 1
  printf '%s-zone-%s-%s' "$PROJECT" "$name" "$(printf '%s' "$end" | cut -c 1-8)"
}

# zone_tags REGION ID: sets ZONE_TAGS to an object with the tags of a zone.
zone_tags() {
  local out
  out=$(aws route53 list-tags-for-resource --region "$1" --resource-type hostedzone --resource-id "$2" --output json) ||
    die "cannot read the tags of the Route 53 zone $2"
  ZONE_TAGS=$(printf '%s' "$out" | jq -ce '.ResourceTagSet.Tags | map({key: .Key, value: .Value}) | from_entries') ||
    die "unexpected output from the AWS CLI when it read the tags of the Route 53 zone $2"
}

# wrong_tags TAGS WANTED: prints a line for each tag that is not as it is wanted. Others do not matter.
wrong_tags() {
  jq -nr --argjson have "$1" --argjson want "$2" '$want | to_entries[] | select($have[.key] != .value)
    | .key + ": it " + (if $have[.key] == null then "is gone" else "says " + ($have[.key] | tojson) end) + ", and should say " + .value' ||
    die "cannot compare the tags of a zone"
}

# zone_wants PROJECT STACK_ID: prints the tags that rdk gives a zone. There is none of the environment, as
# several can share the zone: it would be wrong for all but one.
zone_wants() {
  jq -nc --arg project "$1" --arg stack "$2" '{"@TAG_PROJECT@": $project, "@TAG_STACK@": $stack}'
}

# check_managed_zones: finds each zone of the type managed, or asks whether to make it. It changes nothing.
check_managed_zones() {
  local rows domain region
  rows=$(jq -r --arg a "$ACCOUNT_NAME" '[.environments | to_entries | sort_by(.key)[] | .value | select(.account_name == $a) | .region as $region
      | .dns_zones // {} | .[] | select(.type == "managed") | {domain: .domain, region: $region}]
    | group_by(.domain)[] | .[0] | [.domain, .region] | @tsv' "$DEPLOYMENT_JSON") ||
    die "cannot read the zones of the deployment $DEPLOYMENT"
  [ -n "$rows" ] || return 0
  log ""
  log "== the zones that rdk makes: checking =="
  while IFS=$'\t' read -r domain region <&4; do
    check_managed_zone "$domain" "$region"
  done 4<<<"$rows"
}

# check_managed_zone DOMAIN REGION: the Region is where its stack goes if there is none yet. Only the
# stack says for certain that a zone is ours. Its tags say in which Region to look, if they are right.
check_managed_zone() {
  local domain=$1 region=$2 stack ids id at regions='' found='' doc said='' tags todo=nothing wrong version
  stack=$(zone_stack "$domain") || die "cannot work out the name of the stack of the zone $domain"
  zones_called "$region" "$domain"
  ids=$ZONE_IDS
  for id in $ids; do
    zone_tags "$region" "$id"
    said="$said$(printf '  %s, with the tags %s' "$id" "$ZONE_TAGS" | jq -Rr 'gsub("[[:cntrl:]]"; "")')
"
    at=$(printf '%s' "$ZONE_TAGS" | jq -r --arg account "$ACCOUNT" --arg stack "$stack" '."@TAG_STACK@" // ""
      | (capture("^arn:aws[a-z-]*:cloudformation:(?<region>[a-z0-9-]+):" + $account + ":stack/" + $stack + "/[A-Za-z0-9-]+\\z") | .region) // ""') ||
      die "cannot read the tags of the Route 53 zone $id"
    regions="$regions $at"
  done
  for at in $regions "${REGION_LIST[@]}"; do
    case " $found " in
      *" $at "*) continue ;;
    esac
    stack_state "$at" "$stack"
    if [ "$STACK_STATE" = present ]; then
      found="${found:+$found }$at"
    fi
  done
  case $found in
    *" "*) die "the stack $stack is in several Regions ($found), so it is not certain which has the zone $domain. Find out who made each, and what uses them. Nothing was changed" ;;
  esac

  if [ -z "$found" ]; then
    [ -z "$ids" ] || {
      printf '%s' "$said" >&2
      die "this account already has a public Route 53 zone called $domain (above), and no stack of this project that can be found made it. rdk never takes over what exists. Find out whose it is, and what uses it: another project may have made it, or a person, or somebody deleted the stack $stack. CloudTrail keeps who made a zone for 90 days (CreateHostedZone, in N. Virginia). To have names in that zone on purpose, give it the type route53 in rdk/deployments/$DEPLOYMENT.yaml. Nothing was changed"
    }
    ask_for_zone "$domain" "$region" "$stack"
    remember_stack "$region" "$stack"
    id=ZNEWRDK${#MANAGED[@]}X
    MANAGED+=("$domain $region $stack $id make")
    NEW_ZONES="$NEW_ZONES$domain $id
"
    return 0
  fi

  region=$found
  remember_stack "$region" "$stack"
  doc=$(aws cloudformation describe-stacks --region "$region" --stack-name "$stack" --output json) ||
    die "cannot read the stack $stack in $region"
  said=$(printf '%s' "$doc" | jq -er '.Stacks[0] | [
      (.Parameters // [] | map({key: .ParameterKey, value: .ParameterValue}) | from_entries | .Domain, .RepositoryId),
      (.Outputs // [] | map({key: .OutputKey, value: .OutputValue}) | from_entries | .ZoneId, .ZoneVersion),
      .StackId] | if all(type == "string" and test("^[^[:space:]]+\\z")) then join(" ") else error("incomplete") end') ||
    die "the stack $stack in $region is not as rdk makes it, so it is not certain that the zone $domain is ours. Find out who changed it. Nothing was changed"
  read -r at tags id version said <<<"$said"
  [ "$at" = "$domain" ] || die "the stack $stack in $region is for the zone $at, and not for $domain. Find out who made it. Nothing was changed"
  [ "$tags" = "$REPOSITORY_ID" ] ||
    die "the stack $stack in $region belongs to the repository with id $tags, and not to $REPOSITORY (id $REPOSITORY_ID): another repository with project $PROJECT may use this account. Find out what uses the zone $domain. Nothing was changed"
  case " $ids " in
    *" $id "*) ;;
    *) die "the stack $stack in $region made the zone $id for $domain, and this account has no such zone now${ids:+, but it has $ids}. Somebody deleted it, or it is another. Find out what happened before anything makes a new one: that would have other name servers. CloudTrail keeps who deleted a zone for 90 days (DeleteHostedZone, in N. Virginia). Nothing was changed" ;;
  esac
  log "$domain: rdk's own zone $id, of the stack $stack in $region"
  [ "$ids" = "$id" ] ||
    log "  warning: this account has more public zones of that name ($ids), which rdk did not make. Find out what they are for."
  tags=$(zone_wants "$PROJECT" "$said") || die "cannot work out the tags of the zone $domain"
  zone_tags "$region" "$id"
  wrong=$(wrong_tags "$ZONE_TAGS" "$tags")
  if [ -n "$wrong" ]; then
    log "  Somebody changed its tags. The stack says that the zone is ours, so this run puts them right:"
    log "$(printf '%s\n' "$wrong" | sed 's/^/    /')"
    todo=tag
  fi
  # The stack's own. It gets no tag with its own id, as it has that already.
  wrong=$(wrong_tags "$(printf '%s' "$doc" | jq -c '.Stacks[0].Tags // [] | map({key: .Key, value: .Value}) | from_entries')" "$(printf '%s' "$tags" | jq -c 'del(."@TAG_STACK@")')")
  if [ -n "$wrong" ]; then
    log "  Somebody changed the tags of its stack, so this run puts them right:"
    log "$(printf '%s\n' "$wrong" | sed 's/^/    /')"
    todo=update
  fi
  case $version in
    *[!0-9]*) die "the stack $stack in $region has a malformed ZoneVersion" ;;
  esac
  if [ "$version" -lt "$ZONE_VERSION" ]; then
    log "  Its stack is from an older version of rdk, so this run updates it."
    todo=update
  elif [ "$todo" = update ] && [ "$version" -gt "$ZONE_VERSION" ]; then
    todo=retag
    # All that a newer template asks for, as it was.
    printf '%s' "$doc" | jq '.Stacks[0].Parameters | map({ParameterKey, UsePreviousValue: true})' >"$PARAMS_DIR/$stack-same.json" ||
      die "cannot write the parameters of the stack $stack"
  fi
  printf '%s' "$doc" | jq --arg project "$PROJECT" '[.Stacks[0].Tags // [] | .[] | select(.Key != "@TAG_PROJECT@" and (.Key | startswith("aws:") | not))] + [{Key: "@TAG_PROJECT@", Value: $project}]' >"$PARAMS_DIR/$stack-tags.json" ||
    die "cannot write the tags of the stack $stack"
  MANAGED+=("$domain $region $stack $id $todo")
}

# ask_for_zone DOMAIN REGION STACK: goes on only if the zone is to be made.
ask_for_zone() {
  local answer
  log "$1: this account has no such zone, so rdk makes it:"
  log "  + the public Route 53 zone $1, by the stack $3 in $2"
  log "It costs US\$0.50 a month, from today, and nothing if it is deleted within 12 hours. rdk never deletes it."
  log "Nothing uses it until the zone above it, or the registrar, names its servers. From then on the internet"
  log "finds no other record at or below $1 than those in the new zone. So look there first for records"
  log "that are in use, such as those for email."
  ask_above "$1"
  if [ "$DNS_ASKED" = no ]; then
    log "warning: cannot ask the internet whether $1 has name servers already."
  elif [ -n "$DNS_ANSWER" ]; then
    log ""
    log "The internet has name servers for $1 already: $(printf '%s' "$DNS_ANSWER" | tr '\n' ' ')"
    log "A domain that was just registered has those of its registrar. Otherwise another zone is in use, here or in"
    log "another account. Find out what is in it: a second zone does not have its records."
    [ -t 0 ] || die "Whether to make a second zone for $1 is for a person to say, and there is no terminal to ask on: run this in one. No option answers it. Nothing was changed"
    printf 'Make another zone for %s all the same? Type yes: ' "$1"
    read -r answer || true
    [ "$answer" = yes ] || die "not approved, so nothing was changed"
  fi
  ask "Make the zone $1 in the account $ACCOUNT_NAME ($ACCOUNT)?" "$ALLOW_NEW" --allow-new
}

# managed_zone DOMAIN: sets ZONE_ID to the id that check_managed_zones found for it, or chose.
managed_zone() {
  local entry domain rest
  for entry in ${MANAGED[@]+"${MANAGED[@]}"}; do
    read -r domain rest <<<"$entry"
    if [ "$domain" = "$1" ]; then
      read -r _ _ ZONE_ID _ <<<"$rest"
      return 0
    fi
  done
  die "the zone $1 was not looked for, which is a mistake in rdk"
}

# make_managed_zones: after all is checked, and before the roles, which get the zones' ids.
make_managed_zones() {
  local i domain region stack id todo new
  for i in ${MANAGED[@]+"${!MANAGED[@]}"}; do
    read -r domain region stack id todo <<<"${MANAGED[$i]}"
    case $todo in
      make)
        make_zone "$domain" "$region" "$stack"
        new=$ZONE_ID
        put_zone_id "$id" "$new"
        id=$new
        ;;
      update | retag) update_zone_stack "$domain" "$region" "$stack" "$todo" ;;
    esac
    zone_tags_right "$domain" "$region" "$stack" "$id" "$todo"
    MANAGED[i]="$domain $region $stack $id nothing"
  done
}

# zone_parameters_file DOMAIN STACK: writes the parameters of the stack.
zone_parameters_file() {
  printf '%s\n' "$ZONE_TEMPLATE" >"$PARAMS_DIR/dns-zone.yaml" || die "cannot write the template of the stack $2"
  jq -n --arg domain "$1" --arg project "$PROJECT" --arg id "$REPOSITORY_ID" '{Domain: $domain, Project: $project, RepositoryId: $id}
    | to_entries | map({ParameterKey: .key, ParameterValue: .value})' >"$PARAMS_DIR/$2.json" ||
    die "cannot write the parameters of the stack $2"
}

# make_zone DOMAIN REGION STACK: makes the zone, and sets ZONE_ID.
make_zone() {
  local out id
  log ""
  log "$1: making the zone, with the stack $3 in $2"
  # The question can be open for long.
  zones_called "$2" "$1"
  [ -z "$ZONE_IDS" ] || die "somebody made a zone called $1 since this looked ($ZONE_IDS). Find out who, and what for. No stack was changed"
  zone_parameters_file "$1" "$3"
  # If it fails, AWS deletes the stack and the empty zone. So it gets its protection after that.
  out=$(aws cloudformation create-stack --region "$2" --stack-name "$3" --template-body "file://$PARAMS_DIR/dns-zone.yaml" \
    --parameters "file://$PARAMS_DIR/$3.json" --tags "Key=@TAG_PROJECT@,Value=$PROJECT" --on-failure DELETE --output json) ||
    stopped_at "$2" "$3" "the zone $1 was not made"
  id=$(printf '%s' "$out" | jq -er '.StackId | strings | select(startswith("arn:"))' 2>/dev/null) ||
    stopped_at "$2" "$3" "unexpected output from the AWS CLI when it made the stack $3 in $2"
  aws cloudformation wait stack-create-complete --region "$2" --stack-name "$id" ||
    stopped_at "$2" "$3" "the zone $1 was not made" "For AWS's reasons: aws cloudformation describe-stack-events --region $2 --stack-name $id. Correct that, and run this again"
  stack_output "$2" "$3" ZoneId
  [[ $STACK_OUTPUT =~ ^Z[A-Z0-9]+$ ]] || stopped_at "$2" "$3" "the stack $3 in $2 does not say which zone it made"
  ZONE_ID=$STACK_OUTPUT
  log "$1: the zone is $ZONE_ID"
}

# update_zone_stack DOMAIN REGION STACK TODO: gives the stack this template and its tags, or with retag only
# its tags, as a newer rdk made it. It never replaces the zone, as only another domain would, and that has a
# stack of its own.
update_zone_stack() {
  local out template=(--template-body "file://$PARAMS_DIR/dns-zone.yaml") parameters=$PARAMS_DIR/$3.json
  log ""
  log "$3: updating the stack of the zone $1 in $2"
  if [ "$4" = retag ]; then
    template=(--use-previous-template) parameters=$PARAMS_DIR/$3-same.json
  else
    zone_parameters_file "$1" "$3"
  fi
  if ! out=$(aws cloudformation update-stack --region "$2" --stack-name "$3" "${template[@]}" \
    --parameters "file://$parameters" --tags "file://$PARAMS_DIR/$3-tags.json" --output json 2>&1); then
    case $out in
      *"No updates are to be performed"*) return 0 ;;
    esac
    printf '%s\n' "$out" >&2
    stopped_at "$2" "$3" "the stack $3 in $2 was not updated"
  fi
  aws cloudformation wait stack-update-complete --region "$2" --stack-name "$3" ||
    stopped_at "$2" "$3" "the stack $3 in $2 was not updated"
}

# zone_tags_right DOMAIN REGION STACK ID TODO: turns on the stack's protection, and puts right the zone's
# tags, which CloudFormation does not look at again.
zone_tags_right() {
  local id want wrong list
  aws cloudformation update-termination-protection --region "$2" --stack-name "$3" --enable-termination-protection >/dev/null ||
    stopped_at "$2" "$3" "the termination protection of the stack $3 in $2 was not turned on"
  [ "$5" != nothing ] || return 0
  id=$(aws cloudformation describe-stacks --region "$2" --stack-name "$3" --query 'Stacks[0].StackId' --output text) ||
    die "cannot read the stack $3 in $2"
  want=$(zone_wants "$PROJECT" "$id") || die "cannot work out the tags of the zone $1"
  zone_tags "$2" "$4"
  wrong=$(wrong_tags "$ZONE_TAGS" "$want")
  [ -n "$wrong" ] || return 0
  list=$(printf '%s' "$want" | jq -c 'to_entries | map({Key: .key, Value: .value})') || die "cannot write the tags of the zone $1"
  aws route53 change-tags-for-resource --region "$2" --resource-type hostedzone --resource-id "$4" --add-tags "$list" >/dev/null ||
    stopped_at "$2" "$3" "the tags of the zone $1 ($4) were not put right"
  zone_tags "$2" "$4"
  wrong=$(wrong_tags "$ZONE_TAGS" "$want")
  [ -z "$wrong" ] || stopped_at "$2" "$3" "the zone $1 ($4) still has wrong tags: $wrong"
  log "$1: the zone's tags are right"
}

# put_zone_id STANDS_FOR ID: puts the id of a new zone in the parameters of the roles stacks.
put_zone_id() {
  local entry env stack file
  for entry in "${ROLES[@]}"; do
    read -r env stack <<<"$entry"
    file=$PARAMS_DIR/roles-$env.json
    jq --arg was "$1" --arg is "$2" 'map(.ParameterValue |= (split($was) | join($is)))' "$file" >"$file.new" ||
      die "cannot write the parameters of the roles stack $stack. The zone $2 is made. Run this again"
    mv -- "$file.new" "$file"
  done
}

# say_connections: says of each zone whether the zone above it names its servers, and if not, which
# record a person has to add. All else is done by then.
say_connections() {
  local entry domain region id both
  for entry in ${MANAGED[@]+"${MANAGED[@]}"}; do
    read -r domain region _ id _ <<<"$entry"
    find_zone "$region" "$domain" "$id" "dns_zones in rdk/deployments/$DEPLOYMENT.yaml"
    ask_above "$domain"
    log ""
    if [ "$DNS_ASKED" = no ]; then
      log "$domain: cannot ask the internet whether the zone above it names its servers. They have to be:"
    else
      both=$(LC_ALL=C comm -12 <(printf '%s\n' "$DNS_ANSWER") <(printf '%s\n' "$ZONE_SERVERS")) || die "cannot compare the name servers of $domain"
      if [ -n "$both" ]; then
        log "$domain: connected. The internet uses this zone."
        [ "$DNS_ANSWER" = "$ZONE_SERVERS" ] ||
          log "  warning: not all of its name servers are the zone's. The internet has: $(printf '%s' "$DNS_ANSWER" | tr '\n' ' '). It should have: $(printf '%s' "$ZONE_SERVERS" | tr '\n' ' ')"
        continue
      fi
      log "$domain: NOT CONNECTED YET. Until it is, AWS proves no certificate for a name in it, and a deployment"
      log "that would make one stops. Whoever has the zone above it has to add this record there. If $domain"
      log "itself was registered, set its name servers at the registrar:"
      [ -z "$DNS_ANSWER" ] ||
        log "(The internet has other servers now: $(printf '%s' "$DNS_ANSWER" | tr '\n' ' '). What is in that zone stops being found.)"
    fi
    log "  name:   $domain"
    log "  type:   NS"
    log "  values: $(printf '%s' "$ZONE_SERVERS" | sed '2,$s/^/          /')"
  done
}

# list_unused_zones: says which zones rdk made for this project that no environment here has a domain in. It
# never fails. A zone is found by its tags, wherever its stack is.
list_unused_zones() {
  local region=us-east-1 out ids id name unused='' domains
  case ${REGION_LIST[0]} in
    us-gov-*) region=us-gov-west-1 ;;
    cn-*) region=cn-northwest-1 ;;
  esac
  if ! out=$(aws resourcegroupstaggingapi get-resources --region "$region" --resource-type-filters route53:hostedzone \
    --tag-filters "Key=@TAG_PROJECT@,Values=$PROJECT" "Key=@TAG_STACK@" --output json 2>/dev/null) ||
    ! ids=$(printf '%s' "$out" | jq -er '[.ResourceTagMappingList[].ResourceARN | capture(":hostedzone/(?<id>Z[A-Z0-9]+)\\z") | .id] | join(" ")' 2>/dev/null); then
    log ""
    log "note: cannot look for zones that rdk made and nothing uses."
    return 0
  fi
  domains=$(jq -r --arg a "$ACCOUNT_NAME" '[.accounts[$a] as $number | .environments[] | select(.account == $number) | .dns_zones // {} | .[] | select(.type != "none") | .domain] | unique[]' "$DEPLOYMENT_JSON") || return 0
  for id in $ids; do
    name=$(aws route53 get-hosted-zone --region "${REGION_LIST[0]}" --id "$id" --query HostedZone.Name --output text 2>/dev/null) || continue
    name=${name%.}
    if ! printf '%s\n' "$domains" | jq -Re --arg n "$name" -n '[inputs] | any(. == $n or endswith("." + $n))' >/dev/null; then
      unused="$unused  $name ($id)
"
    fi
  done
  [ -n "$unused" ] || return 0
  log ""
  log "rdk made these zones for this project, and no environment of this deployment has a domain in them:"
  log "${unused%?}"
  log "Each costs US\$0.50 a month, and rdk never deletes one. Find out first what still uses it: another branch, a"
  log "record that a person made, or email. If nothing does, a person can delete it. First take away the NS record"
  log "in the zone above it: if that stays, somebody else may be able to take over the name."
}
`
