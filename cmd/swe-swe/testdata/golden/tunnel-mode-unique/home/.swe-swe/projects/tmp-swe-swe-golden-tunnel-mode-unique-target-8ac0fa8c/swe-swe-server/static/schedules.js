// The homepage's list of scheduled jobs. Agents write the jobs as files
// (/swe-swe:schedule); here the user sees them, and can run, pause and delete.

import { nextText, lastText, alerts, whereText, deleteQuestion } from './modules/schedule-view.js';

const API = '/api/schedules';
const POLL_MS = 15000;
const $ = (id) => document.getElementById(id);

function el(tag, className, text) {
    const e = document.createElement(tag);
    if (className) e.className = className;
    if (text) e.textContent = text;
    return e;
}

function button(text, title, onClick) {
    const b = el('button', 'btn-view', text);
    b.type = 'button';
    b.title = title;
    b.addEventListener('click', () => onClick(b));
    return b;
}

function act(b, job, action) {
    b.disabled = true;
    say('');
    return fetch(API + '/' + encodeURIComponent(job.name) + '/' + action, { method: 'POST' })
        .then((r) => r.json().catch(() => ({})).then((data) => {
            if (!r.ok) throw new Error(data.error || 'the server answered ' + r.status);
        }))
        .then(refresh)
        .catch((err) => {
            b.disabled = false;
            say('Not done, ' + job.name + ': ' + err.message + '.');
        });
}

function say(text) {
    $('schedules-alert').textContent = text;
    $('schedules-alert').hidden = !text;
}

function card(job) {
    const c = el('div', 'session-card schedule' + (job.red ? ' schedule--red' : ''));
    c.dataset.schedule = job.name;
    const top = el('div', 'session-card__top');
    const info = el('div', 'session-card__info');
    // As on the session cards: the title, then the repo.
    const title = el('div', 'session-card__repo');
    const name = el('span', 'session-card__repo-text', [job.name, whereText(job)].filter(Boolean).join(' '));
    name.title = [job.repo, job.prompt].filter(Boolean).join('\n');
    title.appendChild(name);
    info.appendChild(title);
    top.appendChild(info);
    c.appendChild(top);
    for (const text of [lastText(job), nextText(job), job.red ? '' : job.note]) {
        if (text) c.appendChild(el('p', 'schedule__line', text));
    }
    for (const text of alerts(job)) c.appendChild(el('p', 'schedule__alert', text));

    const row = el('div', 'session-card__actions');
    if (job.last && job.last.url) {
        const a = el('a', 'btn-view', job.last.url.startsWith('/session/') ? 'Open session' : 'View last run');
        a.href = job.last.url;
        row.appendChild(a);
    }
    if (!job.problem) {
        row.appendChild(button('Run now', 'Start a run at once, besides the scheduled ones', (b) => act(b, job, 'run')));
        if (!job.finished) {
            row.appendChild(job.paused
                ? button('Resume', 'Run on schedule again, from the next time on', (b) => act(b, job, 'resume'))
                : button('Pause', 'Keep the job but do not run it', (b) => act(b, job, 'pause')));
        }
    }
    row.appendChild(button('Delete', 'Remove the job', (b) => { if (confirm(deleteQuestion(job))) act(b, job, 'delete'); }));
    c.appendChild(row);
    return c;
}

// Redrawn only when something changed: a new card under the pointer or the
// keyboard would lose the click. The day is in it, for "today" and "tomorrow".
let drawn = '';
function draw(data) {
    const jobs = data.jobs || [];
    const now = JSON.stringify(data) + new Date().toDateString();
    if (now === drawn) return;
    drawn = now;
    $('schedules').hidden = !jobs.length;
    const focused = document.activeElement?.closest?.('[data-schedule]')?.dataset.schedule;
    const label = focused && document.activeElement.textContent;
    $('schedules-list').replaceChildren(...jobs.map(card));
    if (focused) {
        const same = [...$('schedules-list').children].find((c) => c.dataset.schedule === focused);
        const buttons = [...(same?.querySelectorAll('.btn-view') || [])];
        (buttons.find((b) => b.textContent === label) || buttons[0])?.focus();
    }
}

function refresh() {
    return fetch(API, { headers: { Accept: 'application/json' }, cache: 'no-store' })
        .then((r) => (r.ok ? r.json() : null))
        .then((data) => { if (data && data.jobs) draw(data); })
        .catch(() => {}); // the next poll tries again
}

if ($('schedules')) {
    refresh();
    setInterval(() => { if (!document.hidden) refresh(); }, POLL_MS);
    document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
}
