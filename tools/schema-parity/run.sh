#!/bin/sh
# Compares the PBAC tables this module's migrations create with the ones
# laravel-pbac creates for the same settings, on SQLite, PostgreSQL, MySQL and
# MariaDB: once on an empty database, and once as an upgrade of a database that
# laravel-pbac 0.7 created. Prints one line per comparison and exits 1 when
# any differs. See README.md for what it needs.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
repository=${PBAC_PHP_REPOSITORY:-https://github.com/kirchDev/laravel-pbac}
current=${PBAC_PHP_VERSION:-0.13.2}
legacy=${PBAC_PHP_LEGACY_VERSION:-0.7.2}
engines=${PBAC_PARITY_ENGINES:-sqlite pgsql mysql mariadb}
work=${PBAC_PARITY_WORK:-$(mktemp -d)}
run="pbac-parity-$$"
php_image=pbac-parity-php

# name keys legacy-organisations: an empty last field is a fresh database,
# 0 an upgrade without organisations, 1 one with roles of organisations.
scenarios="fresh-id:id:
fresh-uuid:uuid:
fresh-ulid:ulid:
upgrade-id:id:0
upgrade-organisations-id:id:1
upgrade-organisations-uuid:uuid:1"

cleanup() {
	for engine in pgsql mysql mariadb; do
		docker rm -f "$run-$engine" >/dev/null 2>&1 || true
	done
	docker network rm "$run" >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

mkdir -p "$work/sqlite" "$work/dumps" "$work/composer"
docker build -q -t "$php_image" "$here" >/dev/null
docker network create "$run" >/dev/null

mount_repository=
case $repository in /*) mount_repository="-v $repository:$repository:ro" ;; esac

# php <version> <driver> <host> <database> [environment...] runs that version's migrations.
php() {
	version=$1 driver=$2 host=$3 database=$4
	shift 4
	# shellcheck disable=SC2086
	docker run --rm --network "$run" -v "$work:/work" -w "/work/php-$version" \
		-e DB_DRIVER="$driver" -e DB_HOST="$host" -e DB_DATABASE="$database" "$@" \
		"$php_image" php migrate.php 2>"$work/php.log" || { cat "$work/php.log" >&2; return 1; }
}

for version in $legacy $current; do
	project="$work/php-$version"
	if [ ! -d "$project/vendor" ]; then
		mkdir -p "$project"
		cp "$here/php/migrate.php" "$project/"
		cat >"$project/composer.json" <<JSON
{
  "repositories": [{ "type": "vcs", "url": "$repository" }],
  "require": { "kirchdev/laravel-pbac": "$version", "orchestra/testbench": "^11.0" },
  "minimum-stability": "stable"
}
JSON
		# shellcheck disable=SC2086
		docker run --rm -v "$work:/work" -w "/work/php-$version" -e COMPOSER_HOME=/work/composer $mount_repository \
			"$php_image" sh -c "git config --global --add safe.directory '*' && composer install --no-progress --quiet"
	else
		cp "$here/php/migrate.php" "$project/"
	fi
done

(cd "$here" && go build -o "$work/schema-parity" .)

# start <engine> runs the engine's server and sets port to its published port.
start() {
	case $1 in
	pgsql)
		docker run -d --name "$run-pgsql" --network "$run" --network-alias pgsql -p 127.0.0.1::5432 \
			-e POSTGRES_USER=pbac -e POSTGRES_PASSWORD=pbac postgres:17-alpine >/dev/null
		port=$(docker port "$run-pgsql" 5432/tcp | sed 's/.*://')
		until docker exec "$run-pgsql" psql -U pbac -h 127.0.0.1 -c 'select 1' >/dev/null 2>&1; do sleep 1; done
		;;
	mysql | mariadb)
		image=mysql:8.4
		[ "$1" = mariadb ] && image=mariadb:11.8
		docker run -d --name "$run-$1" --network "$run" --network-alias "$1" -p 127.0.0.1::3306 \
			-e MYSQL_ROOT_PASSWORD=root -e MARIADB_ROOT_PASSWORD=root "$image" >/dev/null
		port=$(docker port "$run-$1" 3306/tcp | sed 's/.*://')
		until sql "$1" "select 1" >/dev/null 2>&1; do sleep 1; done
		sql "$1" "CREATE USER IF NOT EXISTS 'pbac'@'%' IDENTIFIED BY 'pbac'; GRANT ALL ON *.* TO 'pbac'@'%'"
		;;
	esac
}

# sql <engine> <statement> runs a statement as the server's administrator.
sql() {
	client=mysql
	[ "$1" = mariadb ] && client=mariadb
	docker exec "$run-$1" "$client" -h 127.0.0.1 -uroot -proot -e "$2" 2>/dev/null
}

# database <engine> <name> creates an empty database and sets url to how Go
# reaches it and target to what the PHP container is told.
database() {
	case $1 in
	sqlite)
		rm -f "$work/sqlite/$2.sqlite"
		: >"$work/sqlite/$2.sqlite"
		url="sqlite:$work/sqlite/$2.sqlite" target="/work/sqlite/$2.sqlite"
		;;
	pgsql)
		docker exec "$run-pgsql" psql -q -U pbac -h 127.0.0.1 -c "CREATE DATABASE $2" >/dev/null
		url="postgres://pbac:pbac@127.0.0.1:$port/$2?sslmode=disable" target=$2
		;;
	*)
		sql "$1" "CREATE DATABASE $2"
		url="$1://pbac:pbac@127.0.0.1:$port/$2" target=$2
		;;
	esac
}

failed=0
for engine in $engines; do
	[ "$engine" = sqlite ] || start "$engine"
	for scenario in $scenarios; do
		name=${scenario%%:*}
		rest=${scenario#*:}
		keys=${rest%%:*}
		organisations=${rest#*:}
		id=$(printf '%s' "$name" | tr - _)
		morph=
		[ "$organisations" = 1 ] && morph=organisation

		for side in go php; do
			database "$engine" "${side}_$id"
			if [ -n "$organisations" ]; then
				php "$legacy" "$engine" "$engine" "$target" -e PBAC_KEYS="$keys" -e PBAC_ORGANISATIONS="$organisations"
				DATABASE_URL=$url PBAC_KEYS=$keys "$work/schema-parity" seed
			fi
			if [ "$side" = go ]; then
				DATABASE_URL=$url PBAC_KEYS=$keys PBAC_ORGANISATION_MORPH=$morph "$work/schema-parity" migrate
			else
				php "$current" "$engine" "$engine" "$target" -e PBAC_KEYS="$keys" -e PBAC_ORGANISATION_MORPH="$morph"
			fi
			DATABASE_URL=$url "$work/schema-parity" dump >"$work/dumps/$engine-$name-$side.txt"
		done

		if diff -u "$work/dumps/$engine-$name-php.txt" "$work/dumps/$engine-$name-go.txt" >"$work/dumps/$engine-$name.diff"; then
			echo "same     $engine $name ($(wc -l <"$work/dumps/$engine-$name-go.txt" | tr -d ' ') lines)"
		else
			failed=1
			echo "DIFFERS  $engine $name"
			sed 's/^/         /' "$work/dumps/$engine-$name.diff"
		fi
	done
	[ "$engine" = sqlite ] || docker rm -f "$run-$engine" >/dev/null
done

echo "dumps: $work/dumps"
exit $failed
