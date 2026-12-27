#!/bin/bash
# Builds the release artifacts with `mygo build`.
#
#   scripts/build.sh                  this machine's platform
#   scripts/build.sh linux/amd64 windows/amd64 ...
#
# For each target it fetches the pinned EasyTier core (verified, UPX
# removed) and builds easytier-mygo-svc and easytier-mygo-ctl into
# resources/<goos>-<goarch>/bin, which `mygo build` ships with the app.
# Linux packages depend on GTK and the tray library only: mygo.json sets
# linux.webview to false, as the app shows no web page.
# MYGO_SIGN passes a signing identity to `mygo build -sign` (macOS; unset,
# the app is signed ad hoc).
set -euo pipefail
cd "$(dirname "$0")/.."

targets=("$@")
if [ ${#targets[@]} -eq 0 ]; then
	targets=("$(go env GOOS)/$(go env GOARCH)")
fi

for t in "${targets[@]}"; do
	goos=${t%/*}
	goarch=${t#*/}
	key="$goos-$goarch"
	go run ./tools/deps fetch -platform "$key"
	ext=""
	[ "$goos" = windows ] && ext=".exe"
	svcLdflags="-s -w"
	if [ -n "${EASYTIER_MYGO_SIGNING_KEY:-}" ]; then
		svcLdflags="$svcLdflags -X github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig.requireSigned=true"
	fi
	for cmd in easytier-mygo-svc easytier-mygo-ctl; do
		ldflags="-s -w"
		[ "$cmd" = easytier-mygo-svc ] && ldflags="$svcLdflags"
		# Bash 3.2 treats empty arrays as unset under nounset.
		build_flags=(-trimpath "-ldflags=$ldflags")
		if [ "$cmd" = easytier-mygo-svc ] && [ "$goos" != windows ]; then
			build_flags+=(-tags with_gvisor)
		fi
		CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build "${build_flags[@]}" \
			-o "resources/$key/bin/$cmd$ext" "./cmd/$cmd"
	done
	# Release builds sign the bundle, so the privileged helper can update
	# itself from it without an administrator prompt.
	if [ -n "${EASYTIER_MYGO_SIGNING_KEY:-}" ]; then
		go run ./tools/sign sign -dir "resources/$key/bin" \
			-version "$(sed -n 's/^const Version = "\(.*\)"/\1/p' internal/version/version.go)"
	fi
done

sign=()
if [ -n "${MYGO_SIGN:-}" ]; then
	sign=(-sign "$MYGO_SIGN")
fi
go tool mygo build ${sign[@]+"${sign[@]}"} -platform "$(IFS=,; echo "${targets[*]}")"
