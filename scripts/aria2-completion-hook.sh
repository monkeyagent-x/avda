#!/bin/sh
set -eu

completion_url=${AVDA_WORKFLOW_COMPLETION_URL:-}
instance_id=${AVDA_ARIA2_INSTANCE_ID:-}
admin_token=${AVDA_ADMIN_TOKEN:-}
gid=${1:-}

if [ -z "$completion_url" ] || [ -z "$instance_id" ] || [ -z "$gid" ]; then
	printf '%s\n' "AVDA_WORKFLOW_COMPLETION_URL, AVDA_ARIA2_INSTANCE_ID, and aria2 GID are required" >&2
	exit 2
fi

case "$instance_id" in
	*[!a-zA-Z0-9_-]*|"") printf '%s\n' "Invalid AVDA aria2 instance ID" >&2; exit 2 ;;
esac
case "$gid" in
	*[!a-zA-Z0-9]*|"") printf '%s\n' "Invalid aria2 GID" >&2; exit 2 ;;
esac

payload=$(printf '{"instance_id":"%s","gid":"%s"}' "$instance_id" "$gid")
if [ -n "$admin_token" ]; then
	exec curl --fail-with-body --silent --show-error --max-time 15 \
		-H "Authorization: Bearer $admin_token" \
		-H 'Content-Type: application/json' \
		--data-binary "$payload" "$completion_url"
fi

exec curl --fail-with-body --silent --show-error --max-time 15 \
	-H 'Content-Type: application/json' \
	--data-binary "$payload" "$completion_url"
