#!/bin/bash
# End-to-end smoke test of the daemon and the privileged helper on this
# machine, with a no_tun network on explicit ports (25888/21110). Meant for
# CI runners, which have administrator rights:
#
#   scripts/smoke.sh user     the no-privileges daemon
#   scripts/smoke.sh helper   install the helper, run the network, uninstall
#
# Never run it on a machine whose EasyTier uses the same ports.
set -euo pipefail
cd "$(dirname "$0")/.."
mode=${1:-user}
goos=$(go env GOOS)
key="$goos-$(go env GOARCH)"
ext=""
[ "$goos" = windows ] && ext=".exe"
bin="$PWD/resources/$key/bin"

# Separate invocations in the same CI job can reuse these binaries. Each
# run still owns its data directory, service and cleanup trap.
if [ "${SMOKE_PREPARED:-}" != 1 ]; then
	go run ./tools/deps fetch -platform "$key"
	for cmd in easytier-mygo-svc easytier-mygo-ctl; do
		go build -o "$bin/$cmd$ext" "./cmd/$cmd"
	done
fi
svc="$bin/easytier-mygo-svc$ext"
ctl="$bin/easytier-mygo-ctl$ext"

work=$(mktemp -d)
cat > "$work/net.toml" <<'TOML'
instance_name = "smoke"
hostname = "smoke"
ipv4 = "10.250.9.1"
dhcp = false
listeners = ["tcp://0.0.0.0:21110"]

[network_identity]
network_name = "etm-smoke"
network_secret = "smoke-secret"

[flags]
no_tun = true
TOML

sudo_if_unix() {
	if [ "$goos" = windows ]; then "$@"; else sudo "$@"; fi
}

case "$mode" in
user)
	sock="$work/ctl.sock"
	"$svc" run --host user --socket "$sock" --state-dir "$work/state" --rpc-base 25888 &
	daemon=$!
	sleep 2
	c=("$ctl" -socket "$sock")
	;;
helper)
	if [ "$goos" = windows ]; then
		sid=$(powershell -NoProfile -Command '[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value' | tr -d '\r')
		"$svc" helper install --allow-unsigned --from "$bin" --operator-sid "$sid"
	else
		sudo "$svc" helper install --allow-unsigned --from "$bin" --operator "$(id -u)"
	fi
	"$svc" helper status
	c=("$ctl" -socket "$("$svc" helper socket)")
	for _ in $(seq 1 20); do
		"${c[@]}" info > /dev/null 2>&1 && break
		sleep 1
	done
	;;
*)
	echo "usage: $0 user|helper" >&2
	exit 2
	;;
esac

cleanup() {
	[ -n "${watcher:-}" ] && kill "$watcher" 2>/dev/null || true
	rm -f "$work/fusion.json" "$work/wintun.dll" "$work/loader.test.exe"
	if [ "$mode" = user ]; then
		# Through the API first: on Windows a shell's kill may not reach
		# the native process, which would keep the binaries locked.
		"$ctl" -socket "$sock" shutdown 2>/dev/null || true
		wait "${daemon:-}" 2>/dev/null || true
	else
		sudo_if_unix "$svc" helper uninstall --purge || true
	fi
}
trap cleanup EXIT

# A fresh helper must be able to load both Windows backends in one process.
# Check the live adapter, including the reverse switch, before starting any engine.
if [ "$mode" = helper ] && [ "$goos" = windows ]; then
	cp "$bin/wintun.dll" "$work/wintun.dll"
	go test -c -o "$work/loader.test.exe" ./internal/netmux
	ET_TEST_WINTUN_DLL=1 "$work/loader.test.exe" -test.run='^TestSingWintunModule$' -test.v
	"${c[@]}" fusion mode fusion > /dev/null
	started=$("${c[@]}" info | grep '"started_at"')
	for backend in native sing-tun native; do
		"${c[@]}" fusion adapter "$backend" gvisor auto > /dev/null
		"${c[@]}" fusion status > "$work/fusion.json"
		FUSION_STATUS=$(cygpath -w "$work/fusion.json") FUSION_BACKEND="$backend" powershell -NoProfile -NonInteractive -Command '
			$ErrorActionPreference = "Stop"
			$s = Get-Content -Raw -LiteralPath $env:FUSION_STATUS | ConvertFrom-Json
			if (!$s.active -or $s.ingress -ne "tun" -or $s.error -or !$s.device -or $s.fusion_tun_backend -ne $env:FUSION_BACKEND) { throw "Unexpected Fusion status: $($s.error)" }
			$ip = $s.fusion_ipv4.Split("/")[0]
			$nic = [Net.NetworkInformation.NetworkInterface]::GetAllNetworkInterfaces() | Where-Object Name -eq $s.device
			if (!$nic -or $nic.GetIPProperties().UnicastAddresses.Address.IPAddressToString -notcontains $ip) { throw "Missing Fusion address on $($s.device)" }
			Write-Output "Fusion adapter active: $($s.fusion_tun_backend)"
		'
	done
	[[ $("${c[@]}" info | grep '"started_at"') == "$started" ]]
	"${c[@]}" fusion mode independent > /dev/null
fi

"${c[@]}" create Smoke "$work/net.toml"
id=$("${c[@]}" list | awk '$2 == "Smoke" {print $1}')
"${c[@]}" connect "$id"
"${c[@]}" watch "$id" > "$work/watch.log" 2>&1 &
watcher=$!

# A single node has no peers: "connecting" means the core runs and its
# management portal answers, which is what this test checks.
for _ in $(seq 1 60); do
	state=$("${c[@]}" list | awk '$2 == "Smoke" {print $4}')
	case "$state" in
	connecting | connected)
		echo "smoke ($mode): network is $state"
		"${c[@]}" list
		exit 0
		;;
	esac
	sleep 1
done
echo "smoke ($mode): network never came up" >&2
"${c[@]}" list >&2 || true
"${c[@]}" events >&2 || true
if [ "$mode" = helper ]; then
	case "$goos" in
	linux) sudo journalctl -u easytier-mygo.service --no-pager | tail -30 >&2 ;;
	darwin) sudo tail -30 "/Library/Application Support/EasyTier MyGo/state/helper.log" >&2 ;;
	esac
fi
exit 1
