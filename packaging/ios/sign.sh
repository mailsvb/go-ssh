#!/bin/bash
# Signs an iOS .app for an attached device with a development provisioning
# profile from Xcode.
#
#   packaging/ios/sign.sh <path/to/App.app> <bundle id>
#
# It picks the profile for the bundle id that expires last (an exact match
# wins over a wildcard), embeds it, and signs with the profile's entitlements
# and the first of its certificates that has a private key in the keychain.
set -euo pipefail

app=${1:?usage: sign.sh <App.app> <bundle id>}
appid=${2:?usage: sign.sh <App.app> <bundle id>}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Where Xcode keeps profiles (16 and later, then older); PROFILES_DIR
# replaces both.
dirs=(
	"$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles"
	"$HOME/Library/MobileDevice/Provisioning Profiles"
)
[[ -n ${PROFILES_DIR:-} ]] && dirs=("$PROFILES_DIR")

# get <plist> <key path>: the value as text (dates ISO 8601, data base64,
# arrays their length).
get() { plutil -extract "$2" raw -o - "$1" 2>/dev/null; }

best= best_exp=0 best_rank=0
now=$(date +%s)
shopt -s nullglob
for dir in "${dirs[@]}"; do
	for prov in "$dir"/*.mobileprovision; do
		plist="$tmp/check.plist"
		security cms -D -i "$prov" -o "$plist" 2>/dev/null || continue
		exp=$(get "$plist" ExpirationDate) || continue
		exp=$(date -j -u -f '%Y-%m-%dT%H:%M:%SZ' "$exp" +%s 2>/dev/null) || continue
		((exp > now)) || continue
		id=$(get "$plist" Entitlements.application-identifier) || continue
		team=${id%%.*}
		case "$id" in
			"$team.$appid") rank=2 ;;
			"$team.*") rank=1 ;;
			*) continue ;;
		esac
		if ((rank > best_rank || (rank == best_rank && exp > best_exp))); then
			best=$prov best_exp=$exp best_rank=$rank
		fi
	done
done

if [[ -z $best ]]; then
	cat >&2 <<EOF
sign.sh: no valid provisioning profile for $appid.

Create one once in Xcode (a free Personal Team is enough):
  1. Connect the iPhone and enable Developer Mode on it
     (Settings > Privacy & Security > Developer Mode).
  2. Xcode > File > New > Project > iOS > App. Set Bundle Identifier to
     $appid and Team to your (Personal) Team.
  3. Select the iPhone as run destination and press Run once.
Free profiles expire after 7 days: press Run there again to renew them.
EOF
	exit 1
fi

plist="$tmp/profile.plist"
security cms -D -i "$best" -o "$plist"

# The signing identity: a certificate of the profile with a private key here.
idents=$(security find-identity -v -p codesigning)
sha=
n=$(get "$plist" DeveloperCertificates || echo 0)
for ((i = 0; i < n; i++)); do
	h=$(get "$plist" "DeveloperCertificates.$i" | base64 -D | shasum -a 1 | awk '{print toupper($1)}')
	if grep -q "$h" <<<"$idents"; then
		sha=$h
		break
	fi
done
if [[ -z $sha ]]; then
	echo "sign.sh: none of the certificates in $best has a private key in the keychain" >&2
	exit 1
fi

plutil -extract Entitlements xml1 -o "$tmp/entitlements.plist" "$plist"
cp "$best" "$app/embedded.mobileprovision"
codesign --force --sign "$sha" --entitlements "$tmp/entitlements.plist" --generate-entitlement-der "$app"

name=$(get "$plist" Name)
team=$(get "$plist" TeamName || echo '?')
devices=$(get "$plist" ProvisionedDevices || echo 0)
echo "Signed $app"
echo "  profile: $name ($team)"
echo "  expires: $(date -r "$best_exp" '+%Y-%m-%d %H:%M')"
echo "  devices: $devices"
