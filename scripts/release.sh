#!/usr/bin/env bash
# Release the jira CLI: check that the tree is ready, tag it, build the
# installer. Run it on an up-to-date main after the release PR is merged.
#
#   scripts/release.sh [--dry-run]
#
# It refuses to run unless all of these hold:
#   - the working tree is clean (untracked files count);
#   - the branch is main and HEAD equals origin/main (checked after
#     `git fetch origin main --tags`);
#   - VERSION is a dotted number greater than the highest existing v* tag;
#   - the tag v$VERSION does not exist yet;
#   - the packaging script exists and is executable (checked before tagging);
#   - CHANGELOG.md has a "## $VERSION (YYYY-MM-DD)" heading. The date is set
#     in the release PR, so the tagged commit already carries it. The script
#     never edits files: an edit after the clean-tree check would leave a
#     dirty tree and a tag on a commit that lacks the date. A heading that
#     still says "(unreleased)" is refused.
#
# Then it creates the annotated tag v$VERSION (its message is that version's
# CHANGELOG section) and runs scripts/package-macos.sh, which needs TEAM_ID
# and NOTARY_PROFILE in the environment to sign and notarize. It does not push:
# it prints the next steps.
#
# --dry-run runs every check and prints what it would do, without tagging or
# packaging.
#
# Versions compare numerically, component by component, with missing
# components counted as 0: 0.10.0 > 0.9.1, and 1.0 equals 1.0.0 (so releasing
# 1.0.0 after v1.0 is refused as "not greater").
#
# Environment:
#   RELEASE_ALLOW_BRANCH=1  skip the branch and origin/main checks (testing
#                           only; a failed fetch then only warns)
#   PACKAGE_SCRIPT=PATH     the packaging script to run instead of
#                           scripts/package-macos.sh (testing only)
#
# Internal: scripts/release.sh --compare A B prints -1, 0 or 1.
set -euo pipefail

cd "$(dirname "$0")/.."

# vcmp A B prints -1, 0 or 1 for A <, = or > B.
vcmp() {
	local -a a b
	local i n x y
	IFS=. read -r -a a <<<"$1"
	IFS=. read -r -a b <<<"$2"
	n=${#a[@]}
	((${#b[@]} > n)) && n=${#b[@]}
	for ((i = 0; i < n; i++)); do
		x=$((10#${a[i]:-0}))
		y=$((10#${b[i]:-0}))
		if ((x < y)); then echo -1; return; fi
		if ((x > y)); then echo 1; return; fi
	done
	echo 0
}

if [[ "${1-}" == "--compare" ]]; then
	[[ $# -eq 3 ]] || { echo "usage: release.sh --compare A B" >&2; exit 2; }
	vcmp "$2" "$3"
	exit 0
fi

DRY=0
case "${1-}" in
"") ;;
--dry-run) DRY=1 ;;
*)
	echo "usage: scripts/release.sh [--dry-run]" >&2
	exit 2
	;;
esac
[[ $# -le 1 ]] || { echo "usage: scripts/release.sh [--dry-run]" >&2; exit 2; }

PACKAGE_SCRIPT="${PACKAGE_SCRIPT:-scripts/package-macos.sh}"
ALLOW_BRANCH="${RELEASE_ALLOW_BRANCH-}"

die() {
	echo "error: $*" >&2
	exit 1
}

# 1. Clean tree.
[[ -z "$(git status --porcelain)" ]] || die "the working tree is not clean; commit or remove these first:
$(git status --short)"

# 2. On main, equal to origin/main.
if ! git fetch -q origin main --tags; then
	if [[ "$ALLOW_BRANCH" == 1 ]]; then
		echo "warning: git fetch failed; comparing with the tags and branches already here" >&2
	else
		die "git fetch origin main --tags failed"
	fi
fi
if [[ "$ALLOW_BRANCH" != 1 ]]; then
	branch="$(git rev-parse --abbrev-ref HEAD)"
	[[ "$branch" == main ]] || die "on branch '$branch'; releases are made from main"
	[[ "$(git rev-parse HEAD)" == "$(git rev-parse origin/main)" ]] ||
		die "HEAD differs from origin/main; pull or push first"
fi

# 3. VERSION is valid and greater than every v* tag.
[[ -f VERSION ]] || die "no VERSION file"
version="$(tr -d '[:space:]' <VERSION)"
[[ "$version" =~ ^[0-9]+(\.[0-9]+)*$ ]] || die "VERSION must be dotted numbers (e.g. 0.4.0), got '$version'"
tag="v$version"

# 4. The tag does not exist.
git rev-parse -q --verify "refs/tags/$tag" >/dev/null && die "tag $tag already exists"

highest=""
while IFS= read -r t; do
	[[ "$t" =~ ^v[0-9]+(\.[0-9]+)*$ ]] || continue
	if [[ -z "$highest" || "$(vcmp "${t#v}" "${highest#v}")" == 1 ]]; then
		highest="$t"
	fi
done < <(git tag --list 'v*')
if [[ -n "$highest" && "$(vcmp "$version" "${highest#v}")" != 1 ]]; then
	die "VERSION $version is not greater than the highest tag $highest"
fi

# 5. CHANGELOG has a dated heading for this version.
[[ -f CHANGELOG.md ]] || die "no CHANGELOG.md"
heading="$(grep -E "^## ${version//./\\.}( |\$)" CHANGELOG.md | head -n 1 || true)"
[[ -n "$heading" ]] || die "CHANGELOG.md has no '## $version' heading"
if [[ ! "$heading" =~ ^"## $version ("[0-9]{4}-[0-9]{2}-[0-9]{2}")"$ ]]; then
	die "CHANGELOG.md heading is '$heading'; set the release date, e.g. '## $version ($(date +%Y-%m-%d))', in the release PR"
fi

# 6. The packaging script exists and can run, so a missing or non-executable
# one is found before the tag is made, not after.
[[ -f "$PACKAGE_SCRIPT" ]] || die "the package script $PACKAGE_SCRIPT does not exist"
[[ -x "$PACKAGE_SCRIPT" ]] || die "the package script $PACKAGE_SCRIPT is not executable (chmod +x it)"

# The version's section: its heading up to the next "## " heading.
notes="$(awk -v h="$heading" '
	$0 == h { on = 1; print; next }
	on && /^## / { exit }
	on { print }
' CHANGELOG.md)"

echo "release $version (previous tag: ${highest:-none})"
if ((DRY)); then
	echo "dry run: would create the annotated tag $tag with this message:"
	echo "$notes" | sed 's/^/    /'
	echo "dry run: would run $PACKAGE_SCRIPT $version"
	echo "dry run: nothing tagged or packaged"
	exit 0
fi

# --cleanup=verbatim keeps the "## X.Y.Z (date)" heading, which git would strip as a comment.
git tag -a --cleanup=verbatim "$tag" -m "$notes"
echo "==> tagged $tag"
env -u VERSION "$PACKAGE_SCRIPT" "$version" || {
	echo "error: packaging failed; the tag $tag exists locally (remove it with: git tag -d $tag)" >&2
	exit 1
}

cat <<EOT

Next steps:
  git push origin $tag
  awk '/^## $version /{f=1;next} /^## /{if(f)exit} f' CHANGELOG.md |
    gh release create $tag dist/jira-$version.dmg --verify-tag --title "jira $version" --notes-file -
EOT
