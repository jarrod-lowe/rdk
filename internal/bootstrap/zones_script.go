package bootstrap

import (
	_ "embed"
	"strconv"
	"strings"
)

// dnsRolesTemplate is the stack of the two roles through which a zone is reached by role
// (DD-55), one stack for each pair. It is the same for every project.
//
//go:embed static/dns-roles.yaml
var dnsRolesTemplate []byte

// DNSRolesVersion is the version of dnsRolesTemplate: its DnsRolesVersion output. dns-roles.sh
// never deploys an older one over a newer.
const DNSRolesVersion = 2

//go:embed static/dns-roles.sh
var dnsRolesSource string

// dnsRolesScript is dns-roles.sh. It holds nothing of the project.
func dnsRolesScript() string {
	return strings.NewReplacer("@ZONES_JQ@\n", strings.TrimPrefix(zonesJQ, "\n"), "@DNS@\n", scriptDNS,
		"@DNS_ROLES_VERSION@", strconv.Itoa(DNSRolesVersion)).Replace(dnsRolesSource)
}

// zonesJQ is jq that bootstrap.sh and dns-roles.sh both begin with: what is wrong with the
// zones of an environment in the deployment's JSON, and the roles stack's parameters that
// follow from them, as zoneParameters has them. Those with an id in them come from the lookup.
const zonesJQ = `
def dns_name: type == "string" and test("^[a-z0-9-]+(\\.[a-z0-9-]+)+\\z");
def dns_role: type == "string" and test("^arn:aws[a-z-]*:iam::[0-9]{12}:role/[A-Za-z0-9+=.@_/-]+\\z");
# What is wrong with one zone, or nothing.
def zone_problem:
  if type != "object" or ([.domain, .zone_id, .read_role, .write_role] | any(type != "string")) or (.names | type != "object") or (.need_address_above | type != "array") then "is not well formed"
  elif (.type | IN("route53", "managed", "by-role", "none") | not) then "has a type that this rdk does not know"
  elif (.zone_id | test("^(Z[A-Z0-9]{1,31})?\\z") | not) then "has a malformed zone_id"
  elif .type == "none" then (if .names != {} then "has names, and is of the type none" else empty end)
  elif (.domain | dns_name | not) then "has a malformed domain"
  elif .type == "by-role" and ([.read_role, .write_role] | all(dns_role) | not) then "has a missing or malformed role"
  elif .type == "by-role" and .read_role == .write_role then "has the same role for reading and writing"
  elif ([.names[], .need_address_above[]] | all(dns_name) | not) then "has a malformed name"
  elif .type == "managed" and .zone_id != "" then "has a zone_id, and is of the type managed"
  elif .type == "managed" and (.domain as $in | .names | any(. != $in and (endswith("." + $in) | not))) then "has a name that is not in its domain"
  else empty end;
# Where the record is that proves a name to AWS: 32 characters of its choice, and the name.
def proof_name: "` + ProofPrefix + `" + .;
def zones: (.dns_zones // {}) | to_entries;
def listed($none): unique | if . == [] then $none else join(",") end;
def zone_parameters:
  (.region | if startswith("us-gov-") then "aws-us-gov" elif startswith("cn-") then "aws-cn" else "aws" end) as $partition
  | ("arn:" + $partition + ":iam::000000000000:role/none") as $nobody
  | [zones[] | .value | select(.type != "none")] as $zones
  | [$zones[] | select(.type | IN("route53", "managed")) | .names[]] as $own
  | {
      CertificateNames: ([$zones[] | .names[]] | listed("none.invalid")),
      DnsNames: ($own | listed("none.invalid")),
      DnsProofNames: ([$own[] | proof_name] | listed("_none.none.invalid")),
      DnsReadRoles: ([$zones[] | select(.type == "by-role") | .read_role] | listed($nobody)),
      DnsWriteRoles: ([$zones[] | select(.type == "by-role") | .write_role] | listed($nobody))
    };
`

// scriptDNS is the shell that both have, after log and die: finding a zone with the login of
// whoever runs the script, and asking the internet.
const scriptDNS = `
# ask_dns NAME TYPE: sets DNS_ASKED to yes and DNS_ANSWER to the values, one a line, or DNS_ASKED
# to no when nobody could answer. dig is on a Mac and on most Linux systems, but not on all.
ask_dns() {
  local out
  DNS_ASKED=no
  DNS_ANSWER=
  command -v dig >/dev/null 2>&1 || return 0
  out=$(dig +noall +comments +answer +time=3 +tries=2 "$1." "$2" 2>/dev/null) || return 0
  case $out in
    *"status: NOERROR"* | *"status: NXDOMAIN"*) ;;
    *) return 0 ;;
  esac
  DNS_ASKED=yes
  DNS_ANSWER=$(printf '%s\n' "$out" | awk -v type="$2" '!/^;/ && $4 == type { sub(/\.$/, "", $5); print tolower($5) }' | LC_ALL=C sort -u)
}

# zones_called REGION NAME: sets ZONE_IDS to the public Route 53 zones of this account with exactly that
# name, with a space between two.
zones_called() {
  local out
  out=$(aws route53 list-hosted-zones-by-name --region "$1" --dns-name "$2" --no-paginate --output json) ||
    die "cannot look for the Route 53 zone $2"
  ZONE_IDS=$(printf '%s' "$out" | jq -er --arg n "$2." '[.HostedZones[] | select(.Name == $n and (.Config.PrivateZone | not)) | .Id | sub("^/hostedzone/"; "")] | join(" ")') ||
    die "unexpected output from the AWS CLI when it looked for the Route 53 zone $2"
}

# NEW_ZONES is the zones that bootstrap.sh is about to make, as a line each with the name and what stands
# for the id.
NEW_ZONES=

# new_zone NAME ID: sets ZONE_ID and ZONE_NAME if one of NEW_ZONES has that name or that id (- is none),
# and is false if not.
new_zone() {
  local name id
  while read -r name id; do
    [ -n "$name" ] || continue
    if [ "$name" = "$1" ] || [ "$id" = "$2" ]; then
      ZONE_NAME=$name
      ZONE_ID=$id
      ZONE_SERVERS=
      return 0
    fi
  done <<<"$NEW_ZONES"
  return 1
}

# find_zone REGION DOMAIN ID WHERE: sets ZONE_ID, ZONE_NAME and ZONE_SERVERS (one a line) to
# the public Route 53 zone of this account that the domain is in. That is the zone with the ID,
# or for - the one with the longest name that the domain equals or is under. WHERE is what to
# correct if there is none. One of NEW_ZONES counts too, and has no servers yet.
find_zone() {
  local region=$1 domain=$2 id=$3 where=$4 name out
  if [ "$id" = - ]; then
    name=$domain
    while :; do
      case $name in
        *.*) ;;
        *) die "this account has no public Route 53 zone for $domain. If the zone is in another account, its type is by-role. If it has yet to be made, the type managed makes it. Otherwise correct $where" ;;
      esac
      ! new_zone "$name" - || return 0
      zones_called "$region" "$name"
      case $ZONE_IDS in
        "") name=${name#*.} ;;
        *" "*) die "this account has more than one public Route 53 zone called $name: $ZONE_IDS. Find out which one the internet uses, and put its id in zone_id in $where" ;;
        *) break ;;
      esac
    done
    id=$ZONE_IDS
  elif new_zone - "$id"; then
    return 0
  fi
  out=$(aws route53 get-hosted-zone --region "$region" --id "$id" --output json) || die "cannot read the Route 53 zone $id"
  out=$(printf '%s' "$out" | jq -er '[(.HostedZone.Name | rtrimstr(".")), (.HostedZone.Config.PrivateZone | tostring), ((.DelegationSet.NameServers // [])[] | rtrimstr(".") | ascii_downcase)] | join("\n")') ||
    die "unexpected output from the AWS CLI when it read the Route 53 zone $id"
  ZONE_ID=$id
  ZONE_NAME=$(printf '%s\n' "$out" | sed -n 1p)
  [ "$(printf '%s\n' "$out" | sed -n 2p)" = false ] || die "the Route 53 zone $id ($ZONE_NAME) is private, so the internet cannot use it: correct $where"
  ZONE_SERVERS=$(printf '%s\n' "$out" | sed 1,2d | LC_ALL=C sort -u)
  case .$domain in
    *".$ZONE_NAME") ;;
    *) die "the Route 53 zone $id is for $ZONE_NAME, and $domain is not in that: correct $where" ;;
  esac
}

# check_internet_uses_zone: stops if the internet uses another zone for the name of the one that
# find_zone found. Records in this one would do nothing, and no certificate would be proved.
check_internet_uses_zone() {
  local both
  ask_dns "$ZONE_NAME" NS
  if [ "$DNS_ASKED" = no ]; then
    log "  warning: cannot ask the internet which name servers $ZONE_NAME has, so it is not known that it uses this zone. Going on without that."
    log "  This zone's are: $(printf '%s' "$ZONE_SERVERS" | tr '\n' ' ')"
    return 0
  fi
  [ -n "$DNS_ANSWER" ] ||
    die "the internet knows no name servers for $ZONE_NAME, so nothing in the zone $ZONE_ID would be found. Add an NS record for $ZONE_NAME where the domain above it is kept, or at its registrar, with: $(printf '%s' "$ZONE_SERVERS" | tr '\n' ' ')"
  both=$(LC_ALL=C comm -12 <(printf '%s\n' "$DNS_ANSWER") <(printf '%s\n' "$ZONE_SERVERS")) || die "cannot compare the name servers of $ZONE_NAME"
  [ -n "$both" ] ||
    die "the internet uses other name servers for $ZONE_NAME than the zone $ZONE_ID has, so nothing in it would be found. The internet has: $(printf '%s' "$DNS_ANSWER" | tr '\n' ' '). The zone has: $(printf '%s' "$ZONE_SERVERS" | tr '\n' ' '). Another zone may be the one in use, here or in another account"
  if [ "$DNS_ANSWER" != "$ZONE_SERVERS" ]; then
    log "  warning: the internet has some other name servers for $ZONE_NAME than the zone $ZONE_ID. It has: $(printf '%s' "$DNS_ANSWER" | tr '\n' ' '). The zone has: $(printf '%s' "$ZONE_SERVERS" | tr '\n' ' ')"
  fi
}

# check_parent NAME NAMES: Cognito refuses a name for login pages until the name above it has an A
# record. NAMES, with a space between two, are those of which that is so. One that is right under a
# site of the same dns-zone is not in it, as the deployment makes the site's record first.
check_parent() {
  local parent=${1#*.}
  case " $2 " in
    *" $1 "*) ;;
    *) return 0 ;;
  esac
  ask_dns "$parent" A
  if [ "$DNS_ASKED" = no ]; then
    log "  warning: cannot ask the internet whether $parent has an A record. Cognito refuses $1 without one."
  elif [ -z "$DNS_ANSWER" ]; then
    log "  warning: $parent has no A record on the internet, and Cognito refuses $1 without one, so the deployment would fail."
    log "  Add one before you deploy. Any address will do if nothing else uses $parent: 198.51.100.1 is nobody's."
  fi
}

# warn_of_record REGION NAME: says so if the zone that find_zone found already has a record for the name.
warn_of_record() {
  local region=$1 name=$2 out found
  if ! out=$(aws route53 list-resource-record-sets --region "$region" --hosted-zone-id "$ZONE_ID" --start-record-name "$name" --no-paginate --output json 2>&1); then
    log "  warning: cannot see whether $name has a record already."
    return 0
  fi
  found=$(printf '%s' "$out" | jq -r --arg n "$name." '[.ResourceRecordSets[] | select(.Name == $n and (.Type | IN("A", "AAAA", "CNAME")))
    | .Type + " " + (.AliasTarget.DNSName // ([.ResourceRecords[]?.Value] | join(" ")))] | join(", ")') || die "unexpected output from the AWS CLI when it read the records of the zone $ZONE_ID"
  [ -n "$found" ] || return 0
  log "  warning: $name already has a record in this zone: $found"
  log "  A deployment never takes over a record, so it would stop, unless this project's own made it. Someone"
  log "  made it, perhaps on purpose: another project may have chosen the same name. Find out whose it is"
  log "  first. CloudTrail keeps who changed a zone for 90 days (ChangeResourceRecordSets, in N. Virginia). If"
  log "  the record is in use, choose another name."
}

# records_left REGION ZONE_ID NAME: sets LEFT to the sorts of record that a deployment has yet to
# delete for a name which the definitions no longer have: its addresses, or the proof of its
# certificate. The roles need the name until then. LEFT is empty if there are none.
records_left() {
  local region=$1 zone=$2 name=$3 start out
  LEFT=
  # AWS gives a page of records from a name on, and other names below this one can fill it. So it
  # is asked for the proof too, whose first label begins with _.
  for start in "$name" "_.$name"; do
    if ! out=$(aws route53 list-resource-record-sets --region "$region" --hosted-zone-id "$zone" --start-record-name "$start" --no-paginate --output json 2>&1); then
      case $out in
        *NoSuchHostedZone*) return 0 ;;
        *) ;;
      esac
      log "  warning: cannot read the zone $zone, so it is not known whether $name still has records there."
      LEFT="perhaps still"
      return 0
    fi
    LEFT=$(printf '%s' "$out" | jq -r --arg n "$name." '[.ResourceRecordSets[]
      | select((.Name == $n and (.Type | IN("A", "AAAA")))
          or (.Type == "CNAME" and (.Name | startswith("_") and endswith("." + $n) and (rtrimstr("." + $n) | contains(".") | not)) and any(.ResourceRecords[]?; .Value | contains("acm-validations"))))
      | .Type] | unique | join(" and ")') || die "unexpected output from the AWS CLI when it read the records of the zone $zone"
    [ -z "$LEFT" ] || return 0
  done
}
`

// scriptNames is the rest of what bootstrap.sh does for domain names.
const scriptNames = `
# NAMES_CHANGE compares the roles stack's parameters for domain names with those it has now, for
# what comes and goes. The values that stand for nothing are neither.
NAMES_CHANGE='
def values($k): (map(select(.ParameterKey == $k))[0].ParameterValue // "") | split(",")
  | map(select(IN("", "none", "none.invalid", "_none.none.invalid") or endswith(":000000000000:role/none") or endswith(":hostedzone/NONE") | not));
["CertificateNames", "DnsNames", "DnsReadRoles", "DnsWriteRoles", "DnsZoneArns"] as $keys
| def minus($a; $b): [$keys[] as $k | (($a | values($k)) - ($b | values($k)))[]] | unique;
  {new: minus($want[0]; $have), gone: minus($have; $want[0])}'

# KEEP_NAMES adds to the roles stack's parameters the zones that were found, and the names that are
# on their way out.
KEEP_NAMES='
def split_list: split(",") | map(select(. != ""));
($kept | split_list) as $kept
| ($arns | split_list) as $arns
| ($ids | split_list) as $ids
| {DnsZoneArns: $arns, DnsZoneIds: $ids, DnsNames: $kept, DnsProofNames: ($kept | map("` + ProofPrefix + `" + .)), CertificateNames: ($kept + ($far | split_list))} as $more
| map(.ParameterKey as $k | if ($more[$k] // []) == [] then . else
    .ParameterValue |= (split(",") | map(select(IN("none", "none.invalid", "_none.none.invalid") or endswith(":hostedzone/NONE") | not)) + $more[$k] | unique | join(",")) end)'

# LEAVING is the names of one parameter that the stack has and the definitions do not. A name that
# only CertificateNames has is in a zone that is reached through roles.
LEAVING='
def values($of; $k): ($of | map(select(.ParameterKey == $k))[0].ParameterValue // "") | split(",") | map(select(IN("", "none.invalid") | not));
($want[0]) as $want
| values($have; $of) - values($want; $of) - (if $of == "DnsNames" then [] else values($have; "DnsNames") end) | unique | .[]'

# names_of KIND ENVIRONMENT: prints the full names that the definitions of a kind have in the
# environment, on one line.
names_of() {
  jq -r --arg kind "$1" --arg e "$2" --argjson kinds "$NAME_KINDS" '[.environments[$e].dns_zones // {} | to_entries[] | .key as $zone
    | .value.names | to_entries[] | select($kinds[$zone][.key] == $kind) | .value] | sort | join(" ")' "$DEPLOYMENT_JSON" ||
    die "cannot read the domain names of environment $2"
}

# check_names REGION ENVIRONMENT STACK: finds the zones of one environment's domain names, puts
# their ids in the stack's parameters, shows what the roles may do with them, and asks if that is
# not what the stack has. It changes nothing.
check_names() {
  local region=$1 env=$2 stack=$3 rows zone type domain id read_role write_role names needy name have='[]' changes new gone arns='' ids='' kept='' far='' leaving deployed_zones partition file=$PARAMS_DIR/roles-$2.json
  if [ "$STACK_STATE" = present ]; then
    have=$(aws cloudformation describe-stacks --region "$region" --stack-name "$stack" --query 'Stacks[0].Parameters' --output json) ||
      die "cannot read the parameters of stack $stack in $region"
    printf '%s' "$have" | jq -e 'type == "array" or . == null' >/dev/null 2>&1 || die "unexpected output from the AWS CLI for the parameters of stack $stack"
    [ "$have" != null ] || have='[]'
  fi
  rows=$(jq -r --arg e "$env" '.environments[$e].dns_zones // {} | to_entries[] | select(.value.type != "none") | [.key, .value.type, .value.domain, .value.zone_id, .value.read_role, .value.write_role, ([.value.names[]] | sort | join(" ")), (.value.need_address_above | join(" "))] | map(if . == "" then "-" else . end) | @tsv' "$DEPLOYMENT_JSON") ||
    die "cannot read the domain names of environment $env"
  case $region in
    us-gov-*) partition=aws-us-gov ;;
    cn-*) partition=aws-cn ;;
    *) partition=aws ;;
  esac
  [ -z "$rows" ] || log "$stack: the domain names of environment $env"
  while IFS=$'\t' read -r zone type domain id read_role write_role names needy <&3; do
    [ -n "$zone" ] || continue
    if [ "$names" = - ]; then
      names=
    fi
    if [ "$type" != by-role ]; then
      if [ -z "$names" ]; then
        log "  $zone: nothing has a name in $domain, so nothing is allowed there"
        continue
      fi
      if [ "$type" = managed ]; then
        managed_zone "$domain"
        id=$ZONE_ID
      fi
      find_zone "$region" "$domain" "$id" "dns_zones.$zone of environment $env in rdk/deployments/$DEPLOYMENT.yaml"
      if new_zone - "$ZONE_ID"; then
        log "  $zone: the Route 53 zone $ZONE_NAME, which this run makes"
      else
        log "  $zone: the Route 53 zone $ZONE_NAME ($ZONE_ID) of this account"
        # Of its own zones, the script says at the end what is missing: they can wait for that.
        case " ${MANAGED[*]-} " in
          *" $ZONE_ID "*) ;;
          *) check_internet_uses_zone ;;
        esac
      fi
      arns="${arns:+$arns,}arn:$partition:route53:::hostedzone/$ZONE_ID"
      ids="${ids:+$ids,}$zone=$ZONE_ID"
    else
      log "  $zone: a Route 53 zone for $domain, reached through roles"
      log "    to read:  $read_role"
      log "    to write: $write_role"
      if [ "$id" = - ]; then
        log "    rdk's template makes these: ../dns-roles.sh, run with access to their account. In whichever order."
      fi
    fi
    for name in $names; do
      log "    name: $name"
      check_parent "$name" "$needy"
      if [ "$type" != by-role ] && ! new_zone - "$ZONE_ID" && ! printf '%s' "$have" | jq -e --arg n "$name" 'any(.[]; .ParameterKey == "DnsNames" and (.ParameterValue | split(",") | index([$n])))' >/dev/null; then
        warn_of_record "$region" "$name"
      fi
    done
  done 3<<<"$rows"
  # Names on their way out: a deployment deletes their records with these roles.
  leaving=$(jq -nr --argjson have "$have" --slurpfile want "$file" --arg of DnsNames "$LEAVING") || die "cannot compare the domain names of environment $env"
  deployed_zones=$(printf '%s' "$have" | jq -r 'map(select(.ParameterKey == "DnsZoneArns"))[0].ParameterValue // "" | split(",")[] | split("/")[-1] | select(IN("", "NONE") | not)') ||
    die "cannot read the zones of stack $stack"
  for name in $leaving; do
    for id in $deployed_zones; do
      records_left "$region" "$id" "$name"
      [ -n "$LEFT" ] || continue
      log "  $name: kept until its records are gone ($LEFT in the zone $id). Run this again after the deployment."
      kept="${kept:+$kept,}$name"
      arns="${arns:+$arns,}arn:$partition:route53:::hostedzone/$id"
    done
  done
  # The pipeline needs the id of such a zone too, also if no name is left in it. One that was found
  # above, for the same definition, comes first.
  ids=$(printf '%s' "$have" | jq -r --arg ids "$ids" --arg arns "$arns" 'map(select(.ParameterKey == "DnsZoneIds"))[0].ParameterValue // "" | split(",") as $was
    | ($ids | split(",")) as $ids | ($arns | split(",") | map(split("/")[-1])) as $zones
    | $ids + ($was | map(select(split("=") as $z | ($zones | index([$z[1]])) and ($ids | any(startswith($z[0] + "=")) | not)))) | join(",")') ||
    die "cannot read the zones of stack $stack"
  leaving=$(jq -nr --argjson have "$have" --slurpfile want "$file" --arg of CertificateNames "$LEAVING") || die "cannot compare the domain names of environment $env"
  for name in $leaving; do
    # This login may not read a zone that is elsewhere, but the internet can say.
    ask_dns "$name" A
    if [ "$DNS_ASKED" = no ] || [ -n "$DNS_ANSWER" ]; then
      log "  $name: kept until its records are gone (the internet $([ "$DNS_ASKED" = yes ] && echo "still has an address for it" || echo "cannot be asked")). Run this again after the deployment."
      far="${far:+$far,}$name"
    fi
  done
  if [ -n "$arns$far" ]; then
    jq --arg arns "$arns" --arg ids "$ids" --arg kept "$kept" --arg far "$far" "$KEEP_NAMES" "$file" >"$file.new" ||
      die "cannot write the parameters of the roles stack $stack"
    mv -- "$file.new" "$file"
  fi
  changes=$(jq -cn --argjson have "$have" --slurpfile want "$file" "$NAMES_CHANGE") || die "cannot compare the domain names of environment $env"
  new=$(printf '%s' "$changes" | jq -r '.new[] | "  + " + .')
  gone=$(printf '%s' "$changes" | jq -r '.gone[] | "  - " + .')
  while read -r name id; do
    [ -z "$name" ] || new=${new//arn:$partition:route53:::hostedzone\/$id/the new zone $name}
  done <<<"$NEW_ZONES"
  if [ -z "$new" ] && [ -z "$gone" ]; then
    [ -z "$rows" ] || log "  These are as deployed."
    return 0
  fi
  log ""
  log "$stack: what changes in the domain names, zones and roles of environment $env:"
  [ -z "$new" ] || log "$new"
  [ -z "$gone" ] || log "$gone"
  if [ -n "$new" ]; then
    log "The apply role may change the address records of these names and the records that prove them, and no"
    log "others, and make certificates for them. Both roles may read every record of the zones. In a zone that"
    log "is reached through roles, those roles decide what is allowed."
    ask "Allow what is marked + in the account $ACCOUNT_NAME ($ACCOUNT)?" "$ALLOW_NEW" --allow-new
  fi
  if [ -n "$gone" ]; then
    ask "Take away what is marked -? Another branch may have been bootstrapped with it, and the records and certificates that were made with it must be destroyed first, by a deployment." "$ALLOW_REMOVAL" --allow-removal
  fi
}

# API Gateway needs a role of AWS's own in the account before the first name of an API there (DD-69):
# https://docs.aws.amazon.com/apigateway/latest/developerguide/using-service-linked-roles.html
# The pipeline may make no such role, so it is made here. There is one for the whole account.
API_ROLE=AWSServiceRoleForAPIGateway

# check_api_role REGION: sets API_ROLE_STEP to create when an API has a name in this account, the role is
# not there, and the person says yes, and to - when there is nothing to do. It changes nothing.
check_api_role() {
  local entry env stack names='' more error
  API_ROLE_STEP=-
  for entry in "${ROLES[@]}"; do
    read -r env stack <<<"$entry"
    more=$(names_of http-api "$env")
    names="$names${names:+${more:+ }}$more"
  done
  [ -n "$names" ] || return 0
  log ""
  if error=$(aws iam get-role --region "$1" --role-name "$API_ROLE" --output json 2>&1 >/dev/null); then
    log "$API_ROLE is there, which API Gateway needs for the names of APIs."
    return 0
  fi
  case $error in
    *NoSuchEntity*) ;;
    *) die "cannot look for the role $API_ROLE, which API Gateway needs for the names of APIs: $(printf '%s' "$error" | one_line)" ;;
  esac
  log "API Gateway needs a role of AWS's own in the account for the names of APIs, and it is not there:"
  log "  + $API_ROLE"
  log "It is for: $names"
  log "AWS wrote what it allows, and only API Gateway can use it. It is free, and all projects of the account"
  log "share it. It stays when the names go, and nothing here deletes it."
  ask "Make it in the account $ACCOUNT_NAME ($ACCOUNT)?" "$ALLOW_NEW" --allow-new
  API_ROLE_STEP=create
}

# make_api_role REGION: after a yes.
make_api_role() {
  log ""
  log "$API_ROLE: making the role that API Gateway needs"
  aws iam create-service-linked-role --region "$1" --aws-service-name ops.apigateway.amazonaws.com --output json >/dev/null ||
    die "$API_ROLE was not made, for the reason above. No stack was changed. If something else made it just now, run this again"
}
`
