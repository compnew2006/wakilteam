#!/bin/sh
# Restart WakilTeam if its health check fails. Run from cron every minute.
if ! curl -fsS --max-time 5 http://127.0.0.1:8790/healthz >/dev/null 2>&1; then
  systemctl restart wakilteam
fi
