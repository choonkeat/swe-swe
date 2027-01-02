/**
 * Wording for the homepage's list of scheduled jobs. Side-effect free; shared
 * by schedules.js and its unit tests.
 * @module schedule-view
 */

/** "Tomorrow 06:00": a time as it is in the job's own time zone. */
export function jobTime(iso, timeZone, now = new Date()) {
    const at = new Date(iso);
    const day = (d) => new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(d);
    const clock = new Intl.DateTimeFormat('en-GB', { timeZone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(at);
    // Whole days apart on the calendar, whatever the clocks do.
    const apart = Math.round((Date.parse(day(at)) - Date.parse(day(now))) / 86400000);
    const names = { '-1': 'yesterday', 0: 'today', 1: 'tomorrow' };
    const date = names[apart] || new Intl.DateTimeFormat('en-GB', { timeZone, weekday: 'short', day: 'numeric', month: 'short' }).format(at);
    return date + ' ' + clock;
}

/** "Asia/Singapore" -> "Singapore time". */
export function zoneName(timeZone) {
    if (!timeZone || timeZone === 'UTC') return 'UTC';
    return timeZone.split('/').pop().replace(/_/g, ' ') + ' time';
}

/** When it runs next. */
export function nextText(job, now) {
    if (job.problem) return 'Not running: its file has a mistake';
    if (job.paused) return 'Paused';
    if (!job.next) return 'No next run';
    return 'Next run ' + jobTime(job.next, job.timeZone, now) + ', ' + zoneName(job.timeZone);
}

const STATES = {
    starting: 'starting',
    running: 'not finished yet',
    done: 'done',
    failed: 'failed',
    replaced: 'not marked done',
    skipped: 'skipped',
    closed: 'session ended before it was marked done',
};

/** What became of the last run, '' if there was none. */
export function lastText(job, now) {
    const last = job.last;
    if (!last) return '';
    const text = 'Last run ' + jobTime(last.dueAt, job.timeZone, now) + ': ' + (STATES[last.state] || last.state);
    const more = last.summary || (last.state === 'skipped' ? last.error : '');
    return more ? text + '. ' + more : text;
}

/** What is wrong, as a list of sentences. */
export function alerts(job) {
    const last = job.last || {};
    const failed = last.state === 'failed' || last.state === 'starting' ? last.error : '';
    return [job.problem, job.red ? job.note : '', failed, last.warning]
        .filter(Boolean)
        .map((s) => s[0].toUpperCase() + s.slice(1) + '.');
}

/** Where it runs: folder, worktree, model. */
export function whereText(job) {
    if (!job.repo) return '';
    return [job.repo + (job.branch ? '@' + job.branch : ''), job.model].filter(Boolean).join(', ');
}

/** The question before a job is deleted. */
export function deleteQuestion(job) {
    const open = job.last && (job.last.state === 'running' || job.last.state === 'starting');
    return 'Delete the scheduled job "' + job.name + '"? It will not run again.' +
        (open ? ' The run that is not finished yet stays in its session.' : '');
}
