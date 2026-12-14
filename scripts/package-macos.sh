#!/usr/bin/env bash
# Build a macOS installer for the jira CLI: a universal (arm64 + amd64)
# binary in a .pkg that installs /usr/local/bin/jira and /Applications/Jira
# Setup.app (macos/JiraSetup.swift: enter email and API tokens, check them, save them; install
# the Claude Code plugin), opened after a double-click install
# (macos/scripts/postinstall, which also moves the app back into place when
# Installer put it in "Jira Setup.localized" next to an older bundle id), plus the jira-cli skill as a Claude Code plugin
# in /usr/local/share/jira-cli/claude-plugin. The .pkg is wrapped in a .dmg.
# The plugin and the bare skill also come out as jira-cli-VERSION.plugin and
# jira-cli-skill-VERSION.zip, for a manual upload to the Claude app.
# Needs Go and Xcode's swiftc; validates the plugin when claude is on PATH.
#
#   scripts/package-macos.sh [VERSION]
#
# The version comes from the VERSION file at the repository root. An argument
# or $VERSION overrides it, for test builds only (use scripts/release.sh for a
# release). A missing or empty VERSION file without an override is an error.
#
# Signing and notarization are used when available and skipped otherwise:
#   - the binary and the app are signed with the first "Developer ID
#     Application" identity in the keychain (override: APP_IDENTITY), the .dmg
#     too when it is notarized;
#   - the .pkg is signed with a "Developer ID Installer" identity (override:
#     INSTALLER_IDENTITY); without one it is unsigned;
#   - with TEAM_ID set, only that team's identities are used (identities of
#     other teams in the keychain are ignored);
#   - with NOTARY_PROFILE set (a `xcrun notarytool store-credentials` profile)
#     the .pkg and .dmg are notarized and stapled; this needs a signed .pkg.
#
# Names and the site are settings, with neutral defaults (environment):
#   - PKG_ID: the installer's package identifier and the app's bundle id prefix
#     (default io.github.paulochang.jira-cli);
#   - PLUGIN_MARKETPLACE: the Claude Code marketplace name (default
#     jira-cli-marketplace); the plugin id is jira-cli@PLUGIN_MARKETPLACE and
#     is stamped into the app's Info.plist as JiraPluginID;
#   - PLUGIN_OWNER: marketplace owner and plugin author name (default jira-cli);
#   - JIRA_SITE_URL: an https Jira Cloud site (default empty). Stamped into the
#     app's Info.plist as JiraDefaultSiteURL (Jira Setup's prefilled site) and
#     named in the plugin description and the installer README; empty keeps
#     that text generic.
#
# Output goes to dist/.
set -euo pipefail

cd "$(dirname "$0")/.."

VERSION="${1:-${VERSION:-}}"
if [[ -z "$VERSION" ]]; then
	if [[ ! -f VERSION ]]; then
		echo "error: no VERSION file and no version argument" >&2
		exit 2
	fi
	VERSION="$(tr -d '[:space:]' <VERSION)"
	if [[ -z "$VERSION" ]]; then
		echo "error: the VERSION file is empty" >&2
		exit 2
	fi
fi
PKG_ID="${PKG_ID:-io.github.paulochang.jira-cli}"
PLUGIN_MARKETPLACE="${PLUGIN_MARKETPLACE:-jira-cli-marketplace}"
PLUGIN_OWNER="${PLUGIN_OWNER:-jira-cli}"
JIRA_SITE_URL="${JIRA_SITE_URL:-}"
JIRA_SITE_URL="${JIRA_SITE_URL%/}"
if [[ -n "$JIRA_SITE_URL" && ! "$JIRA_SITE_URL" =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?$ ]]; then
	echo "error: JIRA_SITE_URL must be an https URL without a path, e.g. https://your-site.atlassian.net, got '$JIRA_SITE_URL'" >&2
	exit 2
fi
for v in PKG_ID PLUGIN_MARKETPLACE PLUGIN_OWNER; do
	if [[ ! "${!v}" =~ ^[A-Za-z0-9._-]+$ ]]; then
		echo "error: $v may only hold letters, digits, dots, dashes and underscores, got '${!v}'" >&2
		exit 2
	fi
done
if [[ -n "$JIRA_SITE_URL" ]]; then
	SITE_DESC="your Jira Cloud site ($JIRA_SITE_URL)"
	SITE_HOST="${JIRA_SITE_URL#https://}"
	LOGIN_URL="$JIRA_SITE_URL"
else
	SITE_DESC="your Jira Cloud site"
	SITE_HOST="your Jira site"
	LOGIN_URL="https://your-site.atlassian.net"
fi
DIST="dist"
BUILD="$DIST/build"
PKG="$DIST/jira-$VERSION.pkg"
DMG="$DIST/jira-$VERSION.dmg"
PLUGIN_ZIP="$DIST/jira-cli-$VERSION.plugin"
SKILL_ZIP="$DIST/jira-cli-skill-$VERSION.zip"

if [[ ! "$VERSION" =~ ^[0-9]+(\.[0-9]+)*$ ]]; then
	echo "error: version must be dotted numbers (e.g. 0.1.0), got '$VERSION'" >&2
	exit 2
fi

# The shipped skill must not link a file that is missing. Every relative
# markdown link (resolved from the file that holds it) and every
# references/NAME.md path (from the skill root) has to exist. Runs before
# anything is built.
check_skill_links() { # $1 = the skill directory
	local src="$1" bad=0 f t
	while IFS= read -r f; do
		while IFS= read -r t; do
			t="${t%%#*}"
			case "$t" in "" | http://* | https://* | mailto:* | /*) continue ;; esac
			[[ -e "$(dirname "$f")/$t" ]] || { echo "error: $f links $t, which does not exist" >&2; bad=1; }
		done < <(grep -oE '\]\([^)[:space:]]+\)' "$f" | sed -E 's/^\]\(//; s/\)$//' || true)
		while IFS= read -r t; do
			[[ -e "$src/$t" ]] || { echo "error: $f names $t, which does not exist" >&2; bad=1; }
		done < <(grep -oE 'references/[A-Za-z0-9_.-]+\.md' "$f" | sort -u || true)
	done < <(find "$src" -name '*.md')
	return "$bad"
}
check_skill_links skill/jira-cli || exit 1

# stamp_skill_version adds metadata.version to the frontmatter of the SHIPPED
# copy of SKILL.md, so the skill carries the release version. The copy in the
# repository has none (the VERSION file is the one place that names it).
stamp_skill_version() { # $1 = SKILL.md of the copy
	local tmp="$1.tmp"
	awk -v v="$VERSION" '
		NR == 1 && $0 != "---" { bad = "no frontmatter"; exit 1 }
		/^---$/ { n++; if (n == 2) { print "metadata:"; print "  version: \"" v "\"" } }
		/^metadata:/ && n == 1 { bad = "the repository copy already has metadata"; exit 1 }
		{ print }
		END { if (bad != "") { print "error: SKILL.md: " bad > "/dev/stderr"; exit 1 } if (n < 2) { print "error: SKILL.md: frontmatter is not closed" > "/dev/stderr"; exit 1 } }
	' "$1" >"$tmp" && mv "$tmp" "$1"
}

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

rm -rf "$BUILD" "$PKG" "$DMG" "$PLUGIN_ZIP" "$SKILL_ZIP"
APP="$BUILD/root/Applications/Jira Setup.app"
mkdir -p "$BUILD/root/usr/local/bin" "$APP/Contents/MacOS" "$APP/Contents/Resources" "$BUILD/dmg"

echo "==> building jira $VERSION (arm64, amd64)"
for arch in arm64 amd64; do
	CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" \
		go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$BUILD/jira-$arch" ./cmd/jira
done
BIN="$BUILD/root/usr/local/bin/jira"
lipo -create -output "$BIN" "$BUILD/jira-arm64" "$BUILD/jira-amd64"
chmod 755 "$BIN"

echo "==> building Jira Setup.app (arm64, x86_64)"
for arch in arm64 x86_64; do
	xcrun swiftc -parse-as-library -O -target "$arch-apple-macos15" \
		macos/JiraSetup.swift -o "$BUILD/setup-$arch"
done
lipo -create -output "$APP/Contents/MacOS/Jira Setup" "$BUILD/setup-arm64" "$BUILD/setup-x86_64"
cp macos/AppIcon.icns "$APP/Contents/Resources/AppIcon.icns" # from macos/AppIcon.svg via scripts/make-icon.sh
cat >"$APP/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>CFBundleExecutable</key><string>Jira Setup</string>
	<key>CFBundleIconFile</key><string>AppIcon</string>
	<key>CFBundleIdentifier</key><string>$PKG_ID.setup</string>
	<key>CFBundleName</key><string>Jira Setup</string>
	<key>JiraDefaultSiteURL</key><string>$JIRA_SITE_URL</string>
	<key>JiraPluginID</key><string>jira-cli@$PLUGIN_MARKETPLACE</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>$VERSION</string>
	<key>CFBundleVersion</key><string>$VERSION</string>
	<key>LSMinimumSystemVersion</key><string>15.0</string>
</dict></plist>
EOF

# The jira-cli skill as a Claude Code plugin in a local (directory)
# marketplace. Jira Setup registers it per user with `claude plugin`. Claude
# Code copies the plugin into ~/.claude/plugins/cache at install and update,
# so a newer .pkg takes effect only after `plugin update` (Jira Setup's Update
# button). Both manifests carry $VERSION: `plugin update` compares versions.
echo "==> building the Claude Code plugin"
MKT="$BUILD/root/usr/local/share/jira-cli/claude-plugin"
PLUGIN="$MKT/plugins/jira-cli"
mkdir -p "$MKT/.claude-plugin" "$PLUGIN/.claude-plugin" "$PLUGIN/skills/jira-cli"
cp -R skill/jira-cli/. "$PLUGIN/skills/jira-cli/" # SKILL.md plus references/
find "$PLUGIN/skills/jira-cli" -name .DS_Store -delete
stamp_skill_version "$PLUGIN/skills/jira-cli/SKILL.md"
DESC="Lets Claude use the jira command: Jira issues, JQL, transitions, boards, sprints and Tempo worklogs on $SITE_DESC."
cat >"$MKT/.claude-plugin/marketplace.json" <<EOF
{
  "name": "$PLUGIN_MARKETPLACE",
  "description": "The jira CLI's Claude Code plugin, installed by the jira macOS installer.",
  "owner": { "name": "$PLUGIN_OWNER" },
  "plugins": [
    { "name": "jira-cli", "source": "./plugins/jira-cli", "version": "$VERSION", "description": "$DESC" }
  ]
}
EOF
cat >"$PLUGIN/.claude-plugin/plugin.json" <<EOF
{
  "name": "jira-cli",
  "version": "$VERSION",
  "description": "$DESC",
  "author": { "name": "$PLUGIN_OWNER" }
}
EOF
if command -v claude >/dev/null; then
	claude plugin validate "$MKT" </dev/null >/dev/null || { claude plugin validate "$MKT" </dev/null; exit 1; }
	claude plugin validate "$PLUGIN" </dev/null >/dev/null || { claude plugin validate "$PLUGIN" </dev/null; exit 1; }
else
	echo "    claude not found: plugin manifests not validated"
fi

# The same skill for a manual upload to the Claude app (or claude.ai): the
# plugin as a .plugin zip (manifest at the root), and the bare skill as a zip
# holding jira-cli/SKILL.md. -X leaves out extended attributes and uid/gid.
echo "==> building $PLUGIN_ZIP and $SKILL_ZIP"
(cd "$PLUGIN" && zip -X -q -r "$OLDPWD/$PLUGIN_ZIP" .claude-plugin skills)
(cd "$PLUGIN/skills" && zip -X -q -r "$OLDPWD/$SKILL_ZIP" jira-cli)

# codesign refuses bundles with Finder info or resource forks ("detritus").
xattr -cr "$BUILD/root"
if [[ -n "$APP_IDENTITY" ]]; then
	echo "==> signing binary and app: $(describe "$APP_IDENTITY") [$APP_IDENTITY]"
	codesign --force --options runtime --timestamp -s "$APP_IDENTITY" "$BIN"
	codesign --force --options runtime --timestamp -s "$APP_IDENTITY" "$APP"
else
	echo "==> no Developer ID Application identity: binary and app stay ad-hoc signed"
	codesign --force -s - "$APP"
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
# pkgbuild makes an app relocatable by default: Installer would then update a
# copy found elsewhere on disk instead of installing to /Applications.
pkgbuild --analyze --root "$BUILD/root" "$BUILD/components.plist" >/dev/null
plutil -replace 0.BundleIsRelocatable -bool NO "$BUILD/components.plist"
pkgbuild --root "$BUILD/root" --install-location / \
	--component-plist "$BUILD/components.plist" --scripts macos/scripts \
	--identifier "$PKG_ID" --version "$VERSION" \
	${sign_pkg[@]+"${sign_pkg[@]}"} "$PKG"
[[ -n "$NOTARY_PROFILE" ]] && notarize "$PKG"

echo "==> building $DMG"
cp "$PKG" "$BUILD/dmg/Install jira $VERSION.pkg"
cat >"$BUILD/dmg/README.txt" <<EOF
jira $VERSION - command-line client for Jira Cloud and Tempo Cloud ($SITE_DESC)

Install
  Double-click "Install jira $VERSION.pkg". It installs /usr/local/bin/jira
  (one universal binary for Apple Silicon and Intel Macs) and the Jira Setup
  app, which opens when the installation finishes.

  If macOS says the installer "can't be opened" or "Apple could not verify"
  it, click Done, then open System Settings > Privacy & Security, scroll
  down, click "Open Anyway" next to the installer's name, and open it again.

Set up
  1. Create a Jira API token at
     https://id.atlassian.com/manage-profile/security/api-tokens (a classic
     token is recommended; scoped tokens also work, but need the Jira
     Software read scopes for boards and sprints).
     For Tempo, create a Tempo API token: Tempo > Settings > API Integration
     on $SITE_HOST.
  2. In Jira Setup (in Applications; it opens after installing), enter your
     Jira site URL, your Atlassian email, the Jira API token and the Tempo API token, and click
     "Save & Verify". It checks each token, saves it in your Keychain and
     shows the connection route, boards/sprints and Tempo status and what you
     can do. "Verify" (empty token fields) checks the saved login again.

     In Terminal instead:
       jira login --url $LOGIN_URL --email you@example.com   (paste the Jira token)
       jira login --tempo-token-stdin   (paste the Tempo token, then Ctrl-D)
       jira check
  3. jira help lists all commands.
  4. Using Claude Code? Click "Install" under Claude Code in Jira Setup. It
     adds the jira-cli plugin, which teaches Claude the jira commands, to
     your Claude Code. Restart Claude Code to load it. After installing a
     newer jira, click "Update" there.

     In Terminal instead:
       claude plugin marketplace add /usr/local/share/jira-cli/claude-plugin
       claude plugin install jira-cli@$PLUGIN_MARKETPLACE

  If "jira" is not found, open a new Terminal window. If "jira" runs a
  different program, another one comes first on your PATH (for example
  Homebrew's in /opt/homebrew/bin or ~/go/bin/jira); see: which -a jira

Uninstall
  claude plugin uninstall jira-cli@$PLUGIN_MARKETPLACE
  claude plugin marketplace remove $PLUGIN_MARKETPLACE
  sudo rm /usr/local/bin/jira
  sudo rm -rf /usr/local/share/jira-cli
  sudo rm -rf "/Applications/Jira Setup.app"
  sudo pkgutil --forget $PKG_ID
  security delete-generic-password -s jira-cli   (run it twice: Jira and Tempo tokens)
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
ls -l "$PKG" "$DMG" "$PLUGIN_ZIP" "$SKILL_ZIP"
