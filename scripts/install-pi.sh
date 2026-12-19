#!/bin/sh
set -eu

if [ "$(id -u)" -ne 0 ] || [ "$#" -ne 3 ]; then
    echo "usage: sudo $0 BINARY PUBLIC_KEY_PEM VERSION (vN.N.N)" >&2
    exit 2
fi
binary=$1
key=$2
version=$3
if ! printf '%s\n' "$version" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
    echo "expected a release version such as v1.0.0" >&2
    exit 2
fi
test -f "$binary" && test -f "$key"
if ! command -v cec-ctl >/dev/null 2>&1; then
    echo "note: install v4l-utils to enable optional HDMI-CEC TV schedules" >&2
fi
if [ "$("$binary" -version)" != "$version" ]; then
    echo "binary version does not match the requested release" >&2
    exit 2
fi
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
if ! id dashboardos >/dev/null 2>&1; then
    useradd --system --home-dir /var/lib/dashboardos --no-create-home --user-group dashboardos
fi
install -d -m 0755 /opt/dashboardos/versions/"$version" /etc/dashboardos
install -d -o dashboardos -g dashboardos -m 0700 /var/lib/dashboardos
install -m 0755 "$binary" /opt/dashboardos/versions/"$version"/dashboardos
install -m 0644 "$key" /etc/dashboardos/update.pub
if [ ! -e /var/lib/dashboardos/layout.json ]; then
    install -o dashboardos -g dashboardos -m 0600 "$script_dir/../config/demo.json" /var/lib/dashboardos/layout.json
fi
ln -sfn /opt/dashboardos/versions/"$version"/dashboardos /opt/dashboardos/.current-next
mv -Tf /opt/dashboardos/.current-next /opt/dashboardos/current
install -m 0644 "$script_dir"/dashboardos.service "$script_dir"/dashboardos-update.path "$script_dir"/dashboardos-update.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now dashboardos.service dashboardos-update.path
