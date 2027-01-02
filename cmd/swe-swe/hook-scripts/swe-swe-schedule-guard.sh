#!/bin/sh
# swe-swe schedule guard: CronCreate, Claude's built-in scheduler, keeps its
# jobs in the memory of one Claude process. They are gone after a restart or
# when the session ends, and nobody is told. So a repeated job at a set hour is
# sent to swe-swe's own scheduler (exit 2 feeds stderr back to the agent).
#
# Left alone: one-time reminders, and jobs that run all day long every few
# minutes or hours (the hour starts with "*"). Those are for watching something
# during this session, as /loop does. Sessions without swe-swe's scheduler are
# exempt, as is SWE_ALLOW_CRONCREATE=1.
[ -n "$SWE_SCHEDULES_DIR" ] || exit 0
[ "$SWE_ALLOW_CRONCREATE" = "1" ] && exit 0
# No jq needed. Inside the prompt every quote has a backslash before it, so
# "cron": and "recurring": can only be the tool's own fields.
in=$(cat | tr '\n' ' ')
printf '%s' "$in" | grep -q '"recurring" *: *"*false' && exit 0
hour=$(printf '%s' "$in" | sed -n 's/.*"cron" *: *"[[:space:]]*[^[:space:]"]*[[:space:]][[:space:]]*\([^[:space:]"]*\).*/\1/p')
case "$hour" in
'' | '*'*) exit 0 ;; # not understood, or all day long
esac
cat >&2 <<'GUARDEOF'
BLOCKED: do not use CronCreate for a repeated job. Its jobs are gone when this session ends or swe-swe restarts, and nobody is told. Use swe-swe's own scheduler, which survives both:

1. Call the Skill tool with skill "swe-swe:schedule" and the user's request as args, and follow it. It is not an MCP tool: a job is a JSON file in $SWE_SCHEDULES_DIR/jobs/.
2. Do not use the cloud scheduler (the "schedule" skill, RemoteTrigger) instead: it does not run on this machine.

Only if the user asked for a job that ends with this session: set SWE_ALLOW_CRONCREATE=1 to allow CronCreate.
GUARDEOF
exit 2
