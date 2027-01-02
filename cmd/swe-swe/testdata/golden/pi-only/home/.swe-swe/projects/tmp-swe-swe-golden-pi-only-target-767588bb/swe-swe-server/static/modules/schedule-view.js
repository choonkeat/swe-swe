/**
 * Wording for the homepage's list of scheduled jobs. Side-effect free; shared
 * by schedules.js and its unit tests.
 * @module schedule-view
 */

/** The time zone this browser is set to. */
const browserZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';

const clock = (at, timeZone) => new Intl.DateTimeFormat('en-GB', { timeZone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(at);

/** "GMT+8", as it is at that moment: it moves with daylight saving. */
function offset(at, timeZone) {
    const part = new Intl.DateTimeFormat('en-GB', { timeZone, timeZoneName: 'shortOffset' }).formatToParts(at).find((p) => p.type === 'timeZoneName');
    return /^GMT(\+0)?$/.test(part.value) ? 'UTC' : part.value; // browsers differ
}

/**
 * "tomorrow 06:00 GMT+8", in the reader's own time zone. If the job keeps
 * another one, its time there follows: "today 23:00 UTC (07:00 Asia/Singapore)".
 */
export function jobTime(iso, timeZone, now = new Date(), mine = browserZone()) {
    const at = new Date(iso);
    const day = (d) => new Intl.DateTimeFormat('en-CA', { timeZone: mine, year: 'numeric', month: '2-digit', day: '2-digit' }).format(d);
    // Whole days apart on the calendar, whatever the clocks do.
    const apart = Math.round((Date.parse(day(at)) - Date.parse(day(now))) / 86400000);
    const names = { '-1': 'yesterday', 0: 'today', 1: 'tomorrow' };
    const year = Math.abs(apart) > 300 ? { year: 'numeric' } : {};
    const date = names[apart] || new Intl.DateTimeFormat('en-GB', { timeZone: mine, weekday: 'short', day: 'numeric', month: 'short', ...year }).format(at);
    const there = timeZone && offset(at, timeZone) !== offset(at, mine) ? ' (' + clock(at, timeZone) + ' ' + timeZone + ')' : '';
    return date + ' ' + clock(at, mine) + ' ' + offset(at, mine) + there;
}

/** When it runs next. */
export function nextText(job, now, mine) {
    if (job.problem) return 'Next run: none, its file has a mistake';
    if (job.finished) return 'Next run: none, finished';
    if (job.paused) return 'Next run: paused';
    if (!job.next) return 'Next run: none';
    const left = !job.left ? '' : job.left === 1 ? ' - the last one' : ' - ' + job.left + ' runs left';
    return 'Next run: ' + jobTime(job.next, job.timeZone, now, mine) + left;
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

/** What became of the last run. */
export function lastText(job, now, mine) {
    const last = job.last;
    if (!last) return job.problem ? '' : 'Last run: none yet';
    const text = 'Last run: ' + jobTime(last.dueAt, job.timeZone, now, mine);
    if (last.state === 'done' && last.summary) return text + ' - ' + last.summary;
    const more = last.state === 'skipped' && last.error ? ', ' + last.error : '';
    return text + ' - ' + (STATES[last.state] || last.state) + more;
}

/** What is wrong, as a list of sentences. */
export function alerts(job) {
    const last = job.last || {};
    const failed = last.state === 'failed' || last.state === 'starting' ? last.error : '';
    return [job.problem, job.red ? job.note : '', failed, last.warning]
        .filter(Boolean)
        .map((s) => s[0].toUpperCase() + s.slice(1) + '.');
}

/** Where it runs: repo@branch and model. */
export function whereText(job) {
    if (!job.where) return '';
    return [job.where, job.model].filter(Boolean).join(', ');
}

/** The question before a job is deleted. */
export function deleteQuestion(job) {
    const open = job.last && (job.last.state === 'running' || job.last.state === 'starting');
    return 'Delete the scheduled job "' + job.name + '"? It will not run again.' +
        (open ? ' The run that is not finished yet stays in its session.' : '');
}
