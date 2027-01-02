---
description: Scheduled jobs that survive reboots and crashes. Use whenever the user wants something done at a set time or again and again (every day, each week, remind me every Friday), and to change, pause or delete such a job. Use this, not CronCreate, /loop or /schedule.
---

Manage swe-swe's scheduled jobs: $ARGUMENTS

Use this whenever the user wants something done at a set time or again and again
("every day at 6am", "each Monday"). Do NOT use your own scheduler (CronCreate,
/loop) for that: its jobs are gone when this session ends.

A job is one JSON file. swe-swe-server reads the folder every 30 seconds and, when
a job is due, sends its prompt as a chat message to a session it starts for
scheduled jobs. Jobs with the same repo, branch and model share that session.

## Steps

### 1. Look at what is there

```bash
echo "${SWE_SCHEDULES_DIR:?this swe-swe is too old for scheduled jobs}"
mkdir -p "$SWE_SCHEDULES_DIR/jobs"
tail -n +1 "$SWE_SCHEDULES_DIR"/jobs/*.json "$SWE_SCHEDULES_DIR"/status/*.json 2>/dev/null
```

To list jobs, say for each one what it does, its next run from the status file,
and any `problem` or `note` in it. Then stop.

### 2. Write the job

One file per job, `$SWE_SCHEDULES_DIR/jobs/<name>.json`. The name is short, in
lowercase letters, digits and dashes, for example `x-daily-feed.json`.

```json
{
  "prompt": "Follow /repos/Reading/workspace/off-record/DAILY.md step by step.",
  "repoPath": "/repos/Reading/workspace",
  "cron": "0 6 * * *",
  "timeZone": "Asia/Singapore"
}
```

| Field | Meaning |
|---|---|
| `prompt` | Required. What to do. The agent that gets it has none of this conversation, so name files by full path and say what "finished" means. |
| `repoPath` | Required. Full path of the folder to work in. |
| `cron` | Required. Minute, hour, day of month, month, weekday, in `timeZone`. |
| `timeZone` | Required, for example `Asia/Singapore`. Ask the user if you do not know theirs. |
| `maxRuns` | Stop after this many scheduled runs, 1 to 50. Without it the job has no end. Runs started by hand do not count. |
| `branch` | Work in this branch's worktree instead of the folder itself. |
| `model` | A model other than the default. |
| `extraArgs` | More command line flags for the agent. |
| `skipIfLateHours` | Skip a run that could only start this many hours late. Without it, a missed run is made up for once. |
| `afterCrash` | `"continue"` (default): after a restart in the middle of a run, the agent checks what was done and goes on. `"ask"`: it asks the user first. Use `"ask"` for jobs that send, post, buy or pay. |
| `paused` | `true` keeps the job without running it. |

For something that happens once, such as "remind me on 3 January at 3pm", name the
date in `cron` and add `"maxRuns": 1`: `"cron": "0 15 3 1 *"`. Without `maxRuns` it
would come back every year. To let a finished job run again, change its `cron` or
`maxRuns`; counting then starts over.

Claude asks once whether to trust a folder it has never been opened in, and a
scheduled run would wait there. If `repoPath` is such a folder, or `branch` has no
worktree yet, tell the user to open a session there once.

Only Claude can run scheduled jobs for now. To change a job, edit its file. To
delete it, delete its file, after the user confirmed.

### 3. Check that swe-swe took it

Wait for the next look, then read the status:

```bash
sleep 35; cat "$SWE_SCHEDULES_DIR/status/<name>.json"
```

`next` has the next run times. If there is a `problem`, correct the file and check
again. If no status file appears, tell the user that the scheduler is not running.

### 4. Tell the user

Say what will run, when it runs next (with the time zone), and that the
"Scheduled" list on the swe-swe homepage can run, pause or delete it.

## If you ARE the scheduled run

Your message starts with a clock and `Scheduled [job <name>, run <time>]` and says which `.done` file to
write when you are finished. Write one line there, such as `10 added, 3 muted`. The
user sees it on the homepage.
