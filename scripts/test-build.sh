#!/bin/bash
# Exercise the production argument expansion with the system Bash, including macOS 3.2.
# The stub records build arguments without fetching, signing or writing binaries.
set -euo pipefail
unset EASYTIER_MYGO_SIGNING_KEY MYGO_SIGN
builds=0
go() {
	case "$1" in
		run|tool) return 0 ;;
		build) builds=$((builds + 1)) ;;
		*) return 1 ;;
	esac
	local arg previous='' tags='' output=''
	for arg in "$@"; do
		case "$previous" in
			-tags) tags=$arg ;;
			-o) output=$arg ;;
		esac
		previous=$arg
	done
	case "$output" in
		resources/darwin-*/bin/easytier-mygo-svc|resources/linux-*/bin/easytier-mygo-svc) [[ $tags == with_gvisor ]] ;;
		*/easytier-mygo-ctl|*/easytier-mygo-ctl.exe|*/easytier-mygo-svc.exe) [[ -z $tags ]] ;;
		*) return 1 ;;
	esac
}
source "$(dirname "$0")/build.sh" darwin/arm64 linux/amd64 windows/arm64
[[ $builds == 6 ]]
