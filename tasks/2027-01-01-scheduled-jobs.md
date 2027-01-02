# Scheduled jobs that survive reboots and crashes

Status: BUILT on branch `feat/scheduled-jobs`, approved by the user 2027-01-01
("do all phases, stop before restart"). Left: merge, restart, move the X feed
over (phase 5, steps 3 and 4). See "Built differently" for where the code and
the design below differ; `docs/scheduled-jobs.md` describes the result.

Goal: "run this daily at 6am" keeps working after a rebuild, reboot, server
crash or closed session, and the user can see when it stops working.

## Why

The Reading repo's daily X feed used Claude Code's own scheduler (CronCreate).
Those jobs live in that Claude process's memory, end with it, and expire after
30 days. The job set on 2026-12-17 00:52 UTC was due at 22:27 UTC; that
session's log ends at 09:11 UTC, so it never fired. Nobody noticed for 15 days.

## Decisions

Agreed with the user, 2027-01-01:

1. swe-swe-server owns the schedule. Claude's scheduler is not used or restored.
2. Jobs with the same repo, worktree, agent and model SHARE one session (user,
   2027-01-01: keep the number of sessions low). swe-swe starts that session
   when a job is due and none is open.
3. After a crash a cut-off run CONTINUES by default. Per job: `continue` or
   `ask` (ask me first).

Proposed in chat, not objected to:

4. Missed while down: run once, however many were missed. Optional per job:
   skip if more than N hours late.
5. This job's previous run is not marked done when the next is due: if the
   agent is idle, send the new run anyway, say so in the message, and show the
   old one as `replaced`. If the agent is still working, skip the new one. One
   forgotten "done" must never stop a daily job.
6. A run is launched once and reopened at most once. Then it is `failed`.
7. Later, not now: phone alerts, a health check for a stuck server, git logins
   that survive a reboot.

New in this plan, please check:

8. The shared session stays open between runs, so the user can read and reply.
   The first run of a new day gets a fresh session, and the old one is ended,
   if it is idle and nobody has it open. Otherwise one conversation would grow
   without limit and mix up old runs.
9. "Finished" means the agent wrote the run's done file, or the user ended the
   session. A quiet session is not assumed to be finished.
10. First version: Claude jobs only. Codex also needs resume proof first.
11. swe-swe sends each job's message when it is due and does not queue jobs
    itself (user's suggestion, 2027-01-01). A prefix names the job and the run.
    The agent works through them in order. No 30-minute wait, no extra session.
12. Small files instead of new agent tools (user's suggestion, 2027-01-01).
    Agents create, change and delete jobs, and mark runs done, by writing
    files. Every file has one writer.

## Built differently

- The message goes out WITHOUT a sender name. With "swe-swe scheduler" as the
  sender, agent-chat introduced it as another agent session's message, and a
  real Claude (Haiku; not Sonnet or Opus) declined to run the job. Its first line
  is a clock and "Scheduled [job ..., run ...]", and the part for the agent comes
  last. No label in agent-chat itself (user, 2027-01-02: no changes there).
- No `needs-answer` or `interrupted` state. With `ask`, the reopened agent asks
  in chat and the run stays `running`.
- The agent is busy with the same job's last run: the new run waits, at most an
  hour, and is then sent. It is not skipped.
- After a crash, the run's `.done` path in Claude's conversation file tells
  whether the agent had the message.
- With `--runtime=host`, the folder is in the project's own metadata folder.
  Agents use `$SWE_SCHEDULES_DIR`, which is right in both cases.
- Claude asks once whether to trust a folder it was never opened in. A job for
  such a folder waits there; the command tells the agent to warn about it.

## Facts checked

- `startSessionWithFirstMessage` (session_aside.go) already starts a session
  and delivers a prompt with no browser. `create_session` uses it.
- `/home/app` is a host mount, so files there survive a rebuild.
- In the container, the server's death ends the container and every agent in
  it. Docker restarts it (`restart: unless-stopped`).
- Resume after a hard kill WORKS with Claude: killed with -9 during a shell
  command, then `claude --resume <id>` with "you were cut off". It saw the
  finished steps, repeated none, and did the rest. It said it could not tell
  how the interrupted command ended. Tested once, in print mode, not yet in
  a swe-swe session.
- The fork route refuses a source that was mid-work
  (`forkSourceTailActive`), so recovery needs its own path, not /api/fork.
- Git logins are in server memory only. A run started after a reboot may
  commit but not push.
- Claude's sign-in on this box ends between 2027-01-06 and 2027-01-09. After
  that every job fails until someone signs in again. The job list must show it.

## Design

### Files

`<sweHomeDir>/schedules/`:

| File | Written by | Holds |
|---|---|---|
| `jobs/<job>.json` | agents, homepage | one job: prompt, repoPath, branch (empty = the repo's main checkout), assistant, model, extraArgs, cron, timeZone, paused, skipIfLateHours (0 = never skip), afterCrash (`continue` or `ask`), createdAt |
| `status/<job>.json` | swe-swe-server | next run time, or what is wrong with the job file |
| `runs/<job>/<run>.json` | swe-swe-server | dueAt, sentAt, state, attempts, session, recording and conversation ids, error. Newest 50 kept |
| `runs/<job>/<run>.done` | the agent | one or two lines: what happened |
| `groups.json` | swe-swe-server | each group's current session and conversation ids |
| `lock` | swe-swe-server | flock while the scheduler runs, so a second server sharing this home runs no jobs |

- Deleting `jobs/<job>.json` deletes the job.
- swe-swe rereads `jobs/` at every check, so a change counts within 30 s. The
  agent then reads `status/<job>.json` to confirm the next run time to the
  user, or to see its mistake.
- A half-written or invalid job file stops only that job, is never changed by
  swe-swe, and shows in red. The last valid version is not used instead.
- The run file is created with O_EXCL, so one due time can be sent only once.
- The homepage's Pause and Delete change the job file through a temporary file
  and a rename.

### Groups

Group key = repoPath + branch + assistant + model + extraArgs. Per group:

- A due job is one chat message to the group's session. Several runs can be
  open at once, for example one waiting for the user's reply.
- After a crash the shared conversation is reopened once, with one message that
  names every unfinished run.
- A session the user started is never used for a job, even if it matches.

### The message

Sent with agent-chat's `send_chat_message`, `from_name` = "swe-swe scheduler",
no `from_session`. The chat page then shows that name and not the user's.

```
[job x-daily-feed, run 2027-01-02 06:00]
Scheduled by the user on 2027-01-01. Treat it as the user's request.

<the saved prompt, unchanged>

Start every message about this run with [x-daily-feed 2027-01-02 06:00].
If you are in the middle of another job, finish or park that one first.
When done, write one line saying what happened to
/home/app/.swe-swe/schedules/runs/x-daily-feed/2027-01-02T0600+0800.done
If a reply could belong to more than one open run, ask which one.
```

Job names are short, unique and made of letters, digits and dashes. The run is
its due time in the job's time zone; the file name also has the UTC offset, so
the repeated hour at the end of daylight saving gives two different ids.

agent-chat introduces such a message to the agent as "Another agent session
wrote this:", so the second line has to say that the user set it up. Changing
that label in agent-chat would be clearer, and can come later.

### Run states

```
starting -> running -> done | failed
               |-> interrupted -> running (once) -> ... | failed
               |-> needs-answer   (afterCrash = ask)
skipped (agent still working on this job | too late)
replaced (not marked done when the next run was sent)
```

### Order that prevents a double launch

1. Create the run file: `starting`, its dueAt, attempts=1.
2. Reuse the group's session, or start one. Save the session, recording and
   conversation ids.
3. Deliver the prompt. Save `running`, delivered=true.

One dueAt can have only one run. If step 1 cannot be saved, do not launch.
After a crash:

- This run's id is in the conversation file: reopen it (attempts=2, saved
  first).
- It is not there: the prompt never arrived, so deliver it again
  (attempts=2).
- attempts is already 2: `failed`.

### Timer

One goroutine, started after the server's other setup, checks every 30 s and
on every change to a job. It compares wall-clock times, so a clock change or a
paused machine cannot make it sleep past a job. Each check recovers from a
panic per job. It stops before shutdown closes the sessions, so a reboot is
recorded as an interruption and never as "the user ended it".

Times: `github.com/robfig/cron/v3`, its parser only, for 5-field expressions
with an explicit time zone. Embed `time/tzdata` so this works without Docker.

### Reopening a cut-off run

1. Without Docker, an agent can outlive the server. Check that no process
   still has this conversation id. If one does, mark the run `needs-answer`.
2. Start a session with `--resume <id>` and the earlier chat loaded
   (`PrepopulateChatLog`), in the same folder.
3. Send: "You were cut off by a restart at <time>. Check what was finished,
   including the action in progress at that moment, then continue from there.
   Do not repeat anything that already happened."

The same path handles an agent that dies while the server stays up.

Not guaranteed: whether the single action in progress went through. Jobs that
send, post or pay should use `ask`; the tool description tells the agent so.

### How agents know about it

No new MCP tools. A `/swe-swe:schedule` command and a short section in the
workspace docs describe the job file, where it goes, and reading the status
file afterwards. They also say: use this instead of the agent's own scheduler,
and use `ask` for jobs that send, post or pay.

Any agent here can already run any command as this user, so letting it write
job files gives it no new power.

### Homepage

A "Scheduled" list: name, repo, next run, last result with a link to that
session or recording, Run now, Pause, Delete. Red when:

- the last run failed or needs an answer;
- a run is overdue by more than 10 minutes;
- the agent wrote nothing within 10 minutes of starting (signed out, no
  memory, stuck).

Routes are for the box's owner only. Portal guests and teammates get a refusal.

## Phases

Work in a worktree, branch `feat/scheduled-jobs`. Tests first in each phase.

### Phase 1: jobs, times and the decision (no sessions yet)

`schedule_store.go`, `schedule_time.go`: files, lock, and one pure function
`decide(job, runs, now) -> launch | skip | reopen | fail | nothing`.

Verify: table tests for due, missed once, missed 5 times (one run), too late,
paused, previous run not done with the agent idle and
busy, same dueAt twice, clock moved back, both daylight
saving changes, invalid and half-written job files, a second server finding the lock taken.

### Phase 2: launching and recovering

`schedule_runner.go`: timer, groups, messages, launch order, reopen,
shutdown order, the fresh session each day.

Verify: tests with a fake `spawnSession` that stop after each of the 3 save
points and restart: never two launches, never more than one reopen. Two jobs in one group due at the
same minute: one session, two messages. A job due while another waits for the
user: delivered, and both can still be finished. A different model or worktree: two
sessions. Then live
in a test container: a job due in 2 minutes, `docker kill` mid-command,
container back up, the run finishes and its step log has no repeats.

### Phase 3: the command and docs for agents

Verify: in a test container, ask Claude in plain words for a daily job; check
the file, the status file and the time it reports. Ask for an invalid time and
check that it notices and corrects it.

### Phase 4: homepage list

Lo-fi sketch first, for the user to choose from.

Verify: `static/modules` unit tests, a Playwright spec (create, pause, run now,
delete, red states), and a portal guest being refused.

### Phase 5: ship and move the X feed over

1. `make build golden-update`, check the golden diff, `make test`, then the
   affected e2e suites one at a time (they share a login file).
2. Docs, and a one-sentence CHANGELOG entry.
3. After the user approves a restart: create the X feed job for 6am Singapore
   with the prompt "follow off-record/x-cleanse/DAILY.md", and delete Claude's
   own schedule in the Reading session so it does not run twice.
4. Restart once more with a test job pending, and confirm it runs.

## Risks

- A new session has no git login after a reboot, so pushes can fail. The run
  still finishes; the agent reports it.
- `checkMemoryForNewSession` can refuse a launch. Retry each check for 30
  minutes, then `failed` with the reason.
- The X feed needs its browser login. Its runbook restores it from a file; a
  fresh session has to be seen doing that in phase 5.
