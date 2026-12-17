#!/usr/bin/env bash
# Run the acceptance tests against a throwaway Vikunja container.
#
# Starts vikunja/vikunja (in-memory SQLite, published on a random port of
# 127.0.0.1 only), creates a user through the registration API, runs
# `go test` with TF_ACC=1 and removes the container on every exit path.
# It never talks to any other Vikunja instance.
set -euo pipefail

# The same image as vikunja/vikunja on Docker Hub (Vikunja publishes both);
# ghcr.io is used because Docker Hub refuses the pull on the CI runners.
IMAGE="${VIKUNJA_IMAGE:-ghcr.io/go-vikunja/vikunja:2.8.0}"
NAME="tfvikunja-acc-$$"
GO="${GO:-go}"

# The plugin testing library downloads a Terraform CLI when none is found.
# Make that an explicit choice instead of a surprise.
if ! command -v terraform >/dev/null 2>&1 && [ -z "${TF_ACC_TERRAFORM_PATH:-}" ]; then
	echo "testacc: no terraform CLI on PATH. Install one or set TF_ACC_TERRAFORM_PATH." >&2
	exit 1
fi

random() { od -An -N16 -tx1 /dev/urandom | tr -d ' \n'; }

cleanup() {
	docker rm -f "$NAME" >/dev/null 2>&1 || true
}
trap cleanup EXIT
trap 'exit 130' INT TERM

USERNAME="admin"
PASSWORD="$(random)"

docker run -d --name "$NAME" \
	-p 127.0.0.1::3456 \
	-e VIKUNJA_SERVICE_SECRET="$(random)" \
	-e VIKUNJA_SERVICE_PUBLICURL=http://127.0.0.1:3456/ \
	-e VIKUNJA_SERVICE_ENABLEREGISTRATION=true \
	-e VIKUNJA_DATABASE_TYPE=sqlite \
	-e VIKUNJA_DATABASE_PATH=memory \
	-e VIKUNJA_FILES_BASEPATH=/tmp/vikunja-files \
	-e VIKUNJA_RATELIMIT_NOAUTHLIMIT=10000 \
	"$IMAGE" >/dev/null

PORT="$(docker port "$NAME" 3456/tcp | head -n1 | sed 's/.*://')"
ENDPOINT="http://127.0.0.1:${PORT}"
echo "testacc: $IMAGE as $NAME on $ENDPOINT"

ready=""
for _ in $(seq 1 60); do
	if curl -fsS "$ENDPOINT/api/v1/info" >/dev/null 2>&1; then
		ready=1
		break
	fi
	# A container that already exited will never become ready.
	[ "$(docker inspect -f '{{.State.Running}}' "$NAME")" = true ] || break
	sleep 1
done
if [ -z "$ready" ]; then
	echo "testacc: Vikunja did not become ready; container log:" >&2
	docker logs "$NAME" >&2 || true
	exit 1
fi

if ! curl -fsS -X POST "$ENDPOINT/api/v1/register" \
	-H 'Content-Type: application/json' \
	-d "{\"username\":\"$USERNAME\",\"email\":\"$USERNAME@example.com\",\"password\":\"$PASSWORD\"}" >/dev/null; then
	echo "testacc: registering the test user failed; container log:" >&2
	docker logs "$NAME" >&2 || true
	exit 1
fi

export TF_ACC=1
export VIKUNJA_ENDPOINT="$ENDPOINT"
export VIKUNJA_USERNAME="$USERNAME"
export VIKUNJA_PASSWORD="$PASSWORD"

# On failure show server-side errors from the server log, with the throwaway
# password removed, so a 5xx can be diagnosed.
if ! "$GO" test -count=1 -v -timeout 20m ./internal/provider/; then
	echo "testacc: tests failed; server errors in the Vikunja log:" >&2
	docker logs "$NAME" 2>&1 | grep -E 'ERROR|CRITICAL|WARNING| 5[0-9][0-9] ' | tail -40 | sed "s/$PASSWORD/<password>/g" >&2 || true
	exit 1
fi
