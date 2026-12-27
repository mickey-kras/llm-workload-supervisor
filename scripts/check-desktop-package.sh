#!/usr/bin/env bash
set -euo pipefail
package="${1:?usage: check-desktop-package.sh package.deb}"
test "$(dpkg-deb --field "$package" Package)" = llm-workload-supervisor
case "$(dpkg-deb --field "$package" Architecture)" in amd64|arm64) ;; *) exit 1;; esac
depends="$(dpkg-deb --field "$package" Depends)"
[[ "$depends" == *'librsvg2-common'* ]]
[[ "$depends" == *'gnome-shell (>= 50)'* && "$depends" == *'gnome-shell (<< 51)'* ]]
root="$(mktemp -d)"
trap 'rm -rf "$root"' EXIT
dpkg-deb --extract "$package" "$root"
dpkg-deb --control "$package" "$root/DEBIAN"
version="$(dpkg-deb --field "$package" Version)"
version_check="$(dirname "${BASH_SOURCE[0]}")/desktop-version.cjs"
# Every binary in packaging/release-binaries.json must ship with the package release.
binaries=()
while IFS= read -r binary; do binaries+=("$binary"); done < <(node "$version_check" --list)
test "${#binaries[@]}" -gt 0
releases=()
for binary in "${binaries[@]}"; do
  test -x "$root/usr/bin/$binary"
  embedded_release="$(go version -m "$root/usr/bin/$binary" | sed -n 's/.*deployment.Release=\([^ " ]*\).*/\1/p')"
  releases+=("$embedded_release")
done
node "$version_check" "$version" "${releases[@]}"
for file in extension.js metadata.json model.js contract.js transport.js framing.js dialogs.js check.js check-text.js; do
  test -s "$root/usr/share/gnome-shell/extensions/llm-workload-supervisor@local/$file"
done
for file in usr/share/llm-workload-supervisor/setup-layout.mjs usr/share/llm-workload-supervisor/setup-window.mjs usr/share/llm-workload-supervisor/settings-pages.mjs usr/share/llm-workload-supervisor/presentation.mjs usr/share/llm-workload-supervisor/model-status.mjs usr/share/llm-workload-supervisor/model-check-run.mjs usr/share/llm-workload-supervisor/finish-checks.mjs usr/share/llm-workload-supervisor/progress.mjs usr/share/llm-workload-supervisor/check-progress.mjs usr/share/llm-workload-supervisor/model-reasons.mjs usr/share/llm-workload-supervisor/model-source.mjs usr/share/llm-workload-supervisor/model-download.mjs usr/share/llm-workload-supervisor/model-architecture.mjs usr/share/llm-workload-supervisor/model-report.mjs usr/share/llm-workload-supervisor/icons/comfyui.png usr/share/llm-workload-supervisor/icons/vllm.png usr/share/llm-workload-supervisor/icons/LICENSES.md usr/share/llm-workload-supervisor/setup.js usr/share/llm-workload-supervisor/review.mjs usr/share/llm-workload-supervisor/onboarding.mjs usr/share/llm-workload-supervisor/discovery-ui.mjs usr/share/llm-workload-supervisor/discovery-inputs.mjs usr/share/llm-workload-supervisor/launch-ui.mjs usr/share/llm-workload-supervisor/profile-ui.mjs usr/share/llm-workload-supervisor/limits-ui.mjs usr/share/llm-workload-supervisor/host-protection.mjs usr/share/llm-workload-supervisor/host-page.mjs usr/share/applications/llm-workload-supervisor-setup.desktop usr/lib/systemd/user/llm-workload-supervisor-reconcile.service usr/lib/systemd/user/llm-workload-supervisor-idle.service usr/lib/systemd/user/llm-workload-supervisor-idle.timer usr/share/llm-workload-supervisor/apparmor/llm-workload-supervisor-sandbox-launch usr/libexec/llm-workload-supervisor/allow-sandbox usr/share/polkit-1/actions/io.github.mickey_kras.llm-workload-supervisor.policy usr/share/doc/llm-workload-supervisor/copyright; do
  test -s "$root/$file"
done
# The sandbox helper runs as root through pkexec: root-owned, not writable by others.
helper_listing="$(dpkg-deb --contents "$package" | awk '$NF == "./usr/libexec/llm-workload-supervisor/allow-sandbox" {print $1, $2}')"
test "$helper_listing" = "-rwxr-xr-x root/root"
grep -F '<annotate key="org.freedesktop.policykit.exec.path">/usr/libexec/llm-workload-supervisor/allow-sandbox</annotate>' "$root/usr/share/polkit-1/actions/io.github.mickey_kras.llm-workload-supervisor.policy" > /dev/null
# Every relative import of a packaged setup module must ship in the package.
setup_dir="$root/usr/share/llm-workload-supervisor"
while IFS= read -r module; do
  test -s "$setup_dir/$module" || { echo "missing setup module: $module" >&2; exit 1; }
done < <(grep -ohE "from '\./[^']+'" "$setup_dir"/*.js "$setup_dir"/*.mjs | sed -E "s/^from '\.\/(.*)'$/\1/" | sort -u)
# Preserve architecture and dependency paths: multiple dependencies ship a file
# named LICENSE, so a flattened notice directory is not a valid payload.
notices="$root/usr/share/doc/llm-workload-supervisor/THIRD_PARTY_NOTICES"
for arch in amd64 arm64; do
  uuid_notice="$notices/linux_${arch}/github.com/google/uuid/LICENSE"
  test -s "$uuid_notice"
  grep -F 'Redistribution and use in source and binary forms' "$uuid_notice" > /dev/null
  for dependency in modernc.org/libc golang.org/x/sys; do
    notice="$(find "$notices/linux_${arch}/$dependency" -type f -name '*LICENSE*' -print -quit)"
    test -n "$notice"
    test -s "$notice"
  done
done
grep -F 'The Go Authors' "$notices/go/LICENSE" > /dev/null
# Installation/removal must never run code against logged-in user state.
for script in preinst postinst prerm postrm; do
  test ! -e "$root/DEBIAN/$script"
done
node -e 'const fs=require("node:fs");const m=JSON.parse(fs.readFileSync(process.argv[1]));if(JSON.stringify(m["shell-version"])!==JSON.stringify(["50"]))process.exit(1)' "$root/usr/share/gnome-shell/extensions/llm-workload-supervisor@local/metadata.json"
