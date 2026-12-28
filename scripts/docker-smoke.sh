#!/bin/sh
# Smoke-tests a built image with the hardening from docker-compose.yml: sets up
# a vault, uploads a generated video (transcoded to H.264), streams it back
# with a Range request and locks again. Checks that the container runs
# unprivileged, leaves /work empty and writes no cleartext to /data.
#
# Usage: scripts/docker-smoke.sh [image]   (default obscura:latest)
set -eu

IMAGE=${1:-obscura:latest}
PORT=${SMOKE_PORT:-18080}
NAME=obscura-smoke-$$
VOLUME=$NAME-data
BASE=http://localhost:$PORT
ORIGIN="Origin: $BASE"
TITLE="smoke-title-$$"
TMP=$(mktemp -d)
JAR=$TMP/cookies

cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		echo "--- container logs" >&2
		docker logs "$NAME" >&2 2>&1 || true
	fi
	docker rm -f "$NAME" >/dev/null 2>&1 || true
	docker volume rm "$VOLUME" >/dev/null 2>&1 || true
	rm -rf "$TMP"
	exit "$status"
}
trap cleanup EXIT INT TERM

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

api() {
	curl -sS -b "$JAR" -c "$JAR" "$@"
}

# A named volume starts out owned by the image's user, like a prepared
# bind mount would be.
docker run -d --name "$NAME" \
	-e OBSCURA_ORIGIN="$BASE" \
	-v "$VOLUME:/data" \
	--tmpfs /work:size=512m,mode=0700,uid=10001,gid=10001 \
	--memory 1g --memory-swap 1g \
	--ulimit core=0 \
	--read-only --cap-drop ALL --security-opt no-new-privileges:true \
	-p "127.0.0.1:$PORT:8080" \
	"$IMAGE" >/dev/null

i=0
until curl -fsS -o /dev/null "$BASE/api/status" 2>/dev/null; do
	i=$((i + 1))
	[ "$i" -lt 30 ] || fail "server did not come up"
	sleep 1
done
echo "ok: server up"

[ "$(docker exec "$NAME" id -u)" != 0 ] || fail "container runs as root"
docker exec "$NAME" grep -q ' /work tmpfs ' /proc/mounts || fail "/work is not a tmpfs"
echo "ok: unprivileged, /work on tmpfs"

for license in LICENSE go.txt frontend.txt; do
	docker exec "$NAME" test -s "/usr/share/licenses/obscura/$license" || fail "$license missing in image"
done
curl -fsS "$BASE/third-party-licenses.txt" | grep -q 'SIL OPEN FONT LICENSE' || fail "third-party licenses not served"
echo "ok: license texts"

docker run --rm --entrypoint ffmpeg "$IMAGE" -hide_banner -loglevel error \
	-f lavfi -i testsrc=size=640x360:rate=25 -f lavfi -i sine=frequency=440 \
	-t 2 -c:v mpeg4 -c:a aac -f matroska pipe:1 >"$TMP/in.mkv"
[ -s "$TMP/in.mkv" ] || fail "could not generate test video"

api -f -o /dev/null -H "$ORIGIN" -H 'Content-Type: application/json' \
	-d '{"password":"smoke-test-password"}' "$BASE/api/setup" || fail "setup"
echo "ok: setup"

job=$(api -f -H "$ORIGIN" -F "file=@$TMP/in.mkv;type=video/x-matroska" -F "title=$TITLE" \
	"$BASE/api/upload" | sed -nE 's/.*"job_id":"([0-9a-f-]+)".*/\1/p')
[ -n "$job" ] || fail "upload"
state=
i=0
while [ "$i" -lt 120 ]; do
	state=$(api -f "$BASE/api/jobs" | tr '{' '\n' | grep "\"id\":\"$job\"" |
		sed -nE 's/.*"state":"([a-z]+)".*/\1/p')
	case $state in done | failed | canceled) break ;; esac
	i=$((i + 1))
	sleep 1
done
[ "$state" = "done" ] || fail "job ended in state '$state'"
echo "ok: upload processed"

item=$(api -f "$BASE/api/media" | sed -nE 's/.*"id":"([0-9a-f-]{36})".*/\1/p')
[ -n "$item" ] || fail "item not listed"
code=$(api -o "$TMP/part" -w '%{http_code}' -H 'Range: bytes=0-99' "$BASE/api/media/$item/content")
[ "$code" = 206 ] || fail "range request returned $code"
[ "$(wc -c <"$TMP/part" | tr -d ' ')" = 100 ] || fail "range response has wrong length"
grep -q ftyp "$TMP/part" || fail "content is not an MP4"
echo "ok: range request"

[ -z "$(docker exec "$NAME" ls -A /work)" ] || fail "/work not empty after the job"
for needle in "$TITLE" ftyp moov Lavf; do
	if docker exec "$NAME" grep -rqF "$needle" /data; then
		fail "cleartext '$needle' found in /data"
	fi
done
if docker logs "$NAME" 2>&1 | grep -qF "$TITLE"; then
	fail "title found in logs"
fi
echo "ok: no cleartext in /data or logs, /work empty"

code=$(api -o /dev/null -w '%{http_code}' -H "$ORIGIN" -X POST "$BASE/api/lock")
[ "$code" = 204 ] || fail "lock returned $code"
code=$(api -o /dev/null -w '%{http_code}' "$BASE/api/media")
[ "$code" = 401 ] || fail "media after lock returned $code"
echo "ok: locked"
echo "PASS"
