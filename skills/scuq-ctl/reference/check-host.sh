#!/usr/bin/env bash
# Checks that the programs on this host have the options that a ctl
# binary from the scuq-ctl template uses. It changes nothing.
#
# Usage: bash check-host.sh [CONTAINER ENGINE]...
#   ENGINE is postgres, mariadb, mysql, or mongodb. For each pair, the
#   script checks the database tools in that running container.
set -u
fail=0

# need DESCRIPTION OPTION COMMAND...: the help text of COMMAND must name OPTION.
need() {
	local what="$1" option="$2"
	shift 2
	if "$@" 2>&1 | grep -q -- "$option"; then
		printf 'OK    %s\n' "$what"
	else
		printf 'FAIL  %s: no %s in: %s\n' "$what" "$option" "$*"
		fail=1
	fi
}

need 'podman secret create --replace' '--replace' podman secret create --help
need 'podman secret create --label' '--label' podman secret create --help
need 'podman secret exists' 'exists' podman secret --help
need 'podman volume exists' 'exists' podman volume --help
need 'podman network exists' 'exists' podman network --help
need 'podman login --authfile' '--authfile' podman login --help
need 'systemd-creds --user (systemd 256 or later)' '--user' systemd-creds --help

# The real test of systemd-creds: encrypt and decrypt one value.
scope=()
[ "$(id -u)" -ne 0 ] && scope=(--user)
tmp="$(mktemp)"
if printf 'probe' | systemd-creds "${scope[@]}" encrypt --name=ctl-probe - "$tmp" 2>/dev/null &&
	[ "$(systemd-creds "${scope[@]}" decrypt --name=ctl-probe "$tmp" - 2>/dev/null)" = probe ]; then
	printf 'OK    systemd-creds encrypts and decrypts for this user\n'
else
	printf 'FAIL  systemd-creds cannot encrypt for this user: the store key will be a text file\n'
	fail=1
fi
rm -f "$tmp"

while [ "$#" -ge 2 ]; do
	c="$1" engine="$2"
	shift 2
	case "$engine" in
	postgres)
		need "$c: pg_dump --format" '--format' podman exec "$c" pg_dump --help
		need "$c: pg_restore --single-transaction" '--single-transaction' podman exec "$c" pg_restore --help
		;;
	mariadb)
		need "$c: mariadb-dump --add-drop-database" '--add-drop-database' podman exec "$c" mariadb-dump --help
		need "$c: mariadb --defaults-extra-file" 'defaults-extra-file' podman exec "$c" mariadb --help
		;;
	mysql)
		need "$c: mysqldump --set-gtid-purged" '--set-gtid-purged' podman exec "$c" mysqldump --help
		need "$c: mysqldump --no-tablespaces" '--no-tablespaces' podman exec "$c" mysqldump --help
		need "$c: mysql --defaults-extra-file" 'defaults-extra-file' podman exec "$c" mysql --help
		;;
	mongodb)
		need "$c: mongodump --config" '--config' podman exec "$c" mongodump --help
		need "$c: mongodump --oplog" '--oplog' podman exec "$c" mongodump --help
		need "$c: mongorestore --nsInclude" '--nsInclude' podman exec "$c" mongorestore --help
		;;
	*)
		printf 'FAIL  unknown engine %s\n' "$engine"
		fail=1
		;;
	esac
done
exit "$fail"
