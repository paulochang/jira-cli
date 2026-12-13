#!/bin/sh
# Regenerate macos/AppIcon.icns (the Jira Setup app icon) from
# macos/AppIcon.svg. Run it after editing the SVG and commit both files;
# scripts/package-macos.sh only copies the .icns, so packaging needs no SVG
# renderer. Needs rsvg-convert (brew install librsvg) and iconutil (macOS).
set -eu
cd "$(dirname "$0")/.."
command -v rsvg-convert >/dev/null || { echo "error: rsvg-convert not found (brew install librsvg)" >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
set=$tmp/AppIcon.iconset
mkdir "$set"
for s in 16 32 128 256 512; do
	rsvg-convert -w "$s" -h "$s" macos/AppIcon.svg -o "$set/icon_${s}x${s}.png"
	d=$((s * 2))
	rsvg-convert -w "$d" -h "$d" macos/AppIcon.svg -o "$set/icon_${s}x${s}@2x.png"
done
iconutil -c icns "$set" -o macos/AppIcon.icns
echo "wrote macos/AppIcon.icns"
