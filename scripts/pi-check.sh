#!/bin/sh
set -eu

if [ "$#" -ne 2 ]; then
    echo "usage: $0 DASHBOARD_PID SECONDS" >&2
    exit 2
fi
pid=$1
seconds=$2
case "$pid:$seconds" in
    *[!0-9:]*|:*|*:) echo "PID and seconds must be positive integers" >&2; exit 2 ;;
esac
if [ "$pid" -eq 0 ] || [ "$seconds" -eq 0 ]; then
    echo "PID and seconds must be positive integers" >&2
    exit 2
fi

uname -a
cat /etc/os-release
printf 'display: '
cat /sys/class/graphics/fb0/modes 2>/dev/null || echo 'unavailable'
printf 'time,cpu_lifetime_pct,rss_kib,mem_available_kib,swap_free_kib,temp_millicelsius\n'
elapsed=0
while [ "$elapsed" -lt "$seconds" ]; do
    if ! kill -0 "$pid" 2>/dev/null; then
        echo "dashboard process exited at ${elapsed}s" >&2
        exit 1
    fi
    stats=$(ps -p "$pid" -o %cpu=,rss= | awk '{print $1 "," $2}')
    available=$(awk '/^MemAvailable:/ {print $2}' /proc/meminfo)
    swap=$(awk '/^SwapFree:/ {print $2}' /proc/meminfo)
    temperature=$(cat /sys/class/thermal/thermal_zone0/temp 2>/dev/null || echo unavailable)
    printf '%s,%s,%s,%s,%s\n' "$(date -Is)" "$stats" "$available" "$swap" "$temperature"
    sleep 10
    elapsed=$((elapsed + 10))
done
