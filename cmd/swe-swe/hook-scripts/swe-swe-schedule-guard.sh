#!/bin/sh
# swe-swe schedule guard: CronCreate, Claude's built-in scheduler, keeps its
# jobs in the memory of one Claude process. They are gone after a restart or
# when the session ends, and nobody is told. So a repeated job at a set hour is
# sent to swe-swe's own scheduler (exit 2 feeds stderr back to the agent),
# and so is a one-time reminder for another day.
#
# Left alone: one-time reminders for today, which may need this conversation,
# and jobs that run all day long every few minutes or hours (the hour starts
# with "*"). Those are for watching something during this session, as /loop does. Sessions without swe-swe's scheduler are
# exempt, as is SWE_ALLOW_CRONCREATE=1.
[ -n "$SWE_SCHEDULES_DIR" ] || exit 0
[ "$SWE_ALLOW_CRONCREATE" = "1" ] && exit 0
# No jq needed. Inside the prompt every quote has a backslash before it, so
# "cron": and "recurring": can only be the tool's own fields.
in=$(cat | tr '\n' ' ')
cron=$(printf '%s' "$in" | sed -n 's/.*"cron" *: *"[[:space:]]*\([^"]*\)".*/\1/p')
set -f # the stars are not file names
set -- $cron
if printf '%s' "$in" | grep -q '"recurring" *: *"*false'; then
  # "minute hour day month weekday", in this machine's time zone as for CronCreate.
  case "$3 $4" in
  '* *' | "$(date +%-d) $(date +%-m)" | "$(date +%-d) *") exit 0 ;;
  esac
fi
case "$2" in
'' | '*'*) exit 0 ;; # not understood, or all day long
esac
cat >&2 <<'GUARDEOF'
BLOCKED: do not use CronCreate for a repeated job, or for a reminder on another day. Its jobs are gone when this session ends or swe-swe restarts, and nobody is told. Use swe-swe's own scheduler, which survives both:

1. Call the Skill tool with skill "swe-swe:schedule" and the user's request as args, and follow it. It is not an MCP tool: a job is a JSON file in $SWE_SCHEDULES_DIR/jobs/. For something that happens once, "maxRuns": 1.
2. Do not use the cloud scheduler (the "schedule" skill, RemoteTrigger) instead: it does not run on this machine.

Only if the user asked for a job that ends with this session: set SWE_ALLOW_CRONCREATE=1 to allow CronCreate.
GUARDEOF
exit 2
