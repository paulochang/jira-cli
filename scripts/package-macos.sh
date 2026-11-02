#!/usr/bin/env bash
# Build a macOS installer for the jira CLI: a universal (arm64 + amd64)
# binary in a .pkg that installs /usr/local/bin/jira, wrapped in a .dmg.
#
#   scripts/package-macos.sh [VERSION]      # default 0.1.0, or $VERSION
#
# Signing and notarization are used when available and skipped otherwise:
#   - the binary is signed with the first "Developer ID Application"
#     identity in the keychain (override: APP_IDENTITY), the .dmg too when it
#     is notarized;
#   - the .pkg is signed with a "Developer ID Installer" identity (override:
#     INSTALLER_IDENTITY); without one it is unsigned;
#   - with TEAM_ID set, only that team's identities are used (identities of
#     other teams in the keychain are ignored);
#   - with NOTARY_PROFILE set (a `xcrun notarytool store-credentials` profile)
#     the .pkg and .dmg are notarized and stapled; this needs a signed .pkg.
#
# Output goes to dist/.
set -euo pipefail

cd "$(dirname "$0")/.."

VERSION="${1:-${VERSION:-0.1.0}}"
PKG_ID="io.github.paulochang.jira-cli"
DIST="dist"
BUILD="$DIST/build"
PKG="$DIST/jira-$VERSION.pkg"
DMG="$DIST/jira-$VERSION.dmg"

if [[ ! "$VERSION" =~ ^[0-9]+(\.[0-9]+)*$ ]]; then
	echo "error: version must be dotted numbers (e.g. 0.1.0), got '$VERSION'" >&2
	exit 2
fi

TEAM_ID="${TEAM_ID-}"
identity() { # $1 = policy flag ("-p codesigning" or ""), $2 = name prefix
	# Prints the SHA-1 of the first valid identity whose name starts with $2
	# (and ends in "(TEAM_ID)" when TEAM_ID is set). The hash, not the name,
	# because a renewed certificate keeps the same name and a name that
	# matches two identities is an error for codesign.
	# shellcheck disable=SC2086
	security find-identity -v $1 2>/dev/null |
		awk -v p="\"$2" -v t="(${TEAM_ID:-}" 'index($0, p) && index($0, t) { print $2; exit }'
}
describe() { # $1 = identity (hash or name) -> its name, for log lines
	security find-identity -v | awk -v h="$1" 'index($0, h) { sub(/^[^"]*"/, ""); sub(/"$/, ""); print; exit }'
}
APP_IDENTITY="${APP_IDENTITY-$(identity "-p codesigning" "Developer ID Application")}"
INSTALLER_IDENTITY="${INSTALLER_IDENTITY-$(identity "" "Developer ID Installer")}"
NOTARY_PROFILE="${NOTARY_PROFILE-}"

if [[ -n "$NOTARY_PROFILE" && ( -z "$INSTALLER_IDENTITY" || -z "$APP_IDENTITY" ) ]]; then
	echo "error: NOTARY_PROFILE is set, but notarizing needs both a Developer ID" >&2
	echo "       Application and a Developer ID Installer identity" >&2
	exit 1
fi

notarize() { # $1 = file
	echo "==> notarizing $1"
	xcrun notarytool submit "$1" --keychain-profile "$NOTARY_PROFILE" --wait
	xcrun stapler staple "$1"
}

rm -rf "$BUILD" "$PKG" "$DMG"
mkdir -p "$BUILD/root/usr/local/bin" "$BUILD/dmg"

echo "==> building jira $VERSION (arm64, amd64)"
for arch in arm64 amd64; do
	CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" \
		go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$BUILD/jira-$arch" ./cmd/jira
done
BIN="$BUILD/root/usr/local/bin/jira"
lipo -create -output "$BIN" "$BUILD/jira-arm64" "$BUILD/jira-amd64"
chmod 755 "$BIN"

if [[ -n "$APP_IDENTITY" ]]; then
	echo "==> signing binary: $(describe "$APP_IDENTITY") [$APP_IDENTITY]"
	codesign --force --options runtime --timestamp -s "$APP_IDENTITY" "$BIN"
else
	echo "==> no Developer ID Application identity: binary stays ad-hoc signed"
fi

echo "==> building $PKG"
sign_pkg=()
if [[ -n "$INSTALLER_IDENTITY" ]]; then
	echo "    signing: $(describe "$INSTALLER_IDENTITY") [$INSTALLER_IDENTITY]"
	sign_pkg=(--sign "$INSTALLER_IDENTITY" --timestamp)
else
	echo "    no Developer ID Installer identity: the .pkg is unsigned"
fi
# Extended attributes go into the payload as ._ AppleDouble entries, which
# Installer turns back into attributes (not files). Clear what can be cleared;
# com.apple.provenance can't be removed, so its ._ entries remain.
xattr -cr "$BUILD/root"
pkgbuild --root "$BUILD/root" --install-location / \
	--identifier "$PKG_ID" --version "$VERSION" \
	${sign_pkg[@]+"${sign_pkg[@]}"} "$PKG"
[[ -n "$NOTARY_PROFILE" ]] && notarize "$PKG"

echo "==> building $DMG"
cp "$PKG" "$BUILD/dmg/Install jira $VERSION.pkg"
cat >"$BUILD/dmg/README.txt" <<EOF
jira $VERSION - command-line client for Jira (jira.example.com)

Install
  Double-click "Install jira $VERSION.pkg". It installs /usr/local/bin/jira
  (one universal binary for Apple Silicon and Intel Macs).

  If macOS says the installer "can't be opened" or "Apple could not verify"
  it, click Done, then open System Settings > Privacy & Security, scroll
  down, click "Open Anyway" next to the installer's name, and open it again.

Set up
  1. Create a personal access token in Jira: your avatar > Profile >
     Personal Access Tokens > Create token.
  2. In Terminal:
       jira login --url https://jira.example.com
     and paste the token when asked. It is saved to
     ~/.config/jira-cli/config.json.
  3. Check it works:
       jira me
       jira help

  If "jira" is not found, open a new Terminal window. If "jira" runs a
  different program, another one comes first on your PATH (for example
  Homebrew's in /opt/homebrew/bin or ~/go/bin/jira); see: which -a jira

Uninstall
  sudo rm /usr/local/bin/jira
  sudo pkgutil --forget $PKG_ID
  rm -rf ~/.config/jira-cli
EOF
hdiutil create -quiet -volname "jira $VERSION" -srcfolder "$BUILD/dmg" \
	-format UDZO -ov "$DMG"
# Gatekeeper assesses a signed disk image when it is opened, and rejects it
# if it isn't notarized; an unsigned one isn't assessed (only the .pkg is).
# So sign the image only when it will be notarized as well.
if [[ -n "$NOTARY_PROFILE" ]]; then
	codesign --force --timestamp -s "$APP_IDENTITY" "$DMG"
	notarize "$DMG"
fi

rm -rf "$BUILD"
echo "==> done"
ls -l "$PKG" "$DMG"
