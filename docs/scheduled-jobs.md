# Scheduled jobs

Ask an agent to do something at set times ("every day at 6am, ..."), or run
`/swe-swe:schedule`. The job keeps running after that session ends, and after a
restart or crash of swe-swe. The **Scheduled** list on the homepage shows every job
and can run, pause or delete it.

A job can stop after a number of runs (`maxRuns`): "remind me on 3 January at 3pm" is
a job with one run. Its card then says "finished", and stays until you delete it.

If Claude reaches for its own scheduler for a repeated job at a set hour, or for a
reminder on another day, swe-swe stops it and points it here. That one forgets its jobs when the session ends.

## What happens when a job is due

1. swe-swe-server looks at the jobs every 30 seconds.
2. It sends the job's prompt as a chat message that starts with
   a clock and `Scheduled [job <name>, run <time>]`. Jobs with the same repo, branch, model and flags
   share one session, which swe-swe starts when it is needed. The first run of a new
   day gets a fresh one, unless a run is unfinished or you have the session open.
3. When the agent is finished it writes a line to the run's `.done` file. The
   homepage shows that line.

| Situation | What swe-swe does |
|---|---|
| swe-swe was down when a job was due | Runs it once on start, however many runs were missed. With `skipIfLateHours`, skips it if it is later than that. |
| The server or the agent stops during a run | Reopens the conversation once and asks the agent to check what was done and go on, or to ask you first (`"afterCrash": "ask"`). After a second stop the run is `failed`. |
| The last run was never marked done | Sends the next one anyway and tells the agent about the old one. It waits up to an hour if the agent is still working. |
| A session cannot be started | Tries again for 30 minutes, then the run is `failed`. |

swe-swe cannot know whether the one action in progress at a crash went through. Use
`"afterCrash": "ask"` for jobs that send, post, buy or pay.

## Files

In `$SWE_SCHEDULES_DIR`, which is `/home/app/.swe-swe/schedules` in the container:

| File | Written by |
|---|---|
| `jobs/<job>.json` | Agents and the homepage. Delete it to delete the job. |
| `status/<job>.json` | swe-swe: the next run times, or what is wrong with the job file. |
| `runs/<job>/<run>.json` | swe-swe: one run. The newest 50 are kept. |
| `runs/<job>/<run>.done` | The agent, when the run is finished. |

The fields of a job file are described in `/swe-swe:schedule`.

## Limits

- Claude only, for now. It must be signed in.
- Git logins are kept in memory only, so a run after a restart can commit but may
  not be able to push.
- Claude asks once whether to trust a folder it was never opened in. Open a session
  there once before scheduling a job for it.
- A red card on the homepage is the only alert.
