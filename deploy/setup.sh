#!/bin/sh
# Starts the platform on a server that already has Docker. Safe to run again.
#   ./deploy/setup.sh deploy.example.com apps.example.com
set -eu
stop() { echo "STOPPED: $*" >&2; exit 1; }
[ $# = 2 ] || stop "tell me two addresses: one for the dashboard and one for the projects"
cd "$(dirname "$0")"

docker compose version >/dev/null || stop "this needs Docker with its compose plugin"
docker buildx version >/dev/null || stop "this needs Docker with its buildx plugin"
[ "$(df -Pk . | awk 'NR==2 {print $4}')" -gt 4000000 ] || stop "less than 4 GB of disk is free"

echo "1. Passwords"
if [ -f .env ]; then
	echo "   Keeping the ones in deploy/.env"
else
	umask 077
	cat >.env <<END
DOMAIN=$1
APPS_DOMAIN=$2
PASSWORD=$(openssl rand -hex 16)
WEBHOOK_SECRET=$(openssl rand -hex 32)
END
	echo "   Made new ones in deploy/.env"
fi

# Builds may only use 1 GB. Prove it here, before a build can slow down
# everything else on the server. The first build must work, the second must not.
echo "2. Checking that builds stay inside their limit (about a minute)"
log=$(mktemp)
trap 'docker buildx rm limit-test >/dev/null 2>&1 || true; rm -f "$log"' EXIT
docker buildx rm limit-test >/dev/null 2>&1 || true
docker buildx create --name limit-test --driver docker-container \
	--driver-opt memory=1g,memory-swap=1g,cpu-period=100000,cpu-quota=100000 >/dev/null
try() { printf 'FROM alpine\nRUN %s\n' "$1" | docker buildx build --builder limit-test --progress=plain - >"$log" 2>&1; }
try 'echo hello' || { tail -20 "$log"; stop "limited builds don't work on this server"; }
echo "   A small build works"
if try "awk 'BEGIN { s = \"x\"; while (length(s) < 1000000000) s = s s }'"; then stop "a build used 1.5 GB, so the limit doesn't hold"; fi
grep -qiE 'killed|cannot allocate|exit code: 137' "$log" || { tail -20 "$log"; stop "the large build failed for another reason"; }
echo "   A build that wants 1.5 GB is stopped"

echo "3. Building and starting the platform (a few minutes)"
docker compose --progress quiet up -d --build --wait || { docker compose logs --tail 20; stop "it didn't start"; }

echo
echo "READY. The platform is running. Visitors can't reach it until Caddy is connected."
echo "To see your password: grep ^PASSWORD $(pwd)/.env"
