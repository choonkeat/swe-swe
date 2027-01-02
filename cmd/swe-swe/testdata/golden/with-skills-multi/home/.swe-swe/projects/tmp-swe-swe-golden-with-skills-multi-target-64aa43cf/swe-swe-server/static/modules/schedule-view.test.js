import { test } from 'node:test';
import assert from 'node:assert/strict';
import { jobTime, nextText, lastText, alerts, whereText, deleteQuestion } from './schedule-view.js';

const SG = 'Asia/Singapore';
const now = new Date('2027-01-01T10:00:00Z'); // 18:00 in Singapore

test('times are in the time zone of the reader', () => {
    assert.equal(jobTime('2027-01-01T22:00:00Z', SG, now, SG), 'tomorrow 06:00 GMT+8');
    assert.equal(jobTime('2026-12-31T00:00:00Z', SG, now, SG), 'yesterday 08:00 GMT+8');
    assert.equal(jobTime('2027-01-01T16:00:00Z', SG, now, SG), 'tomorrow 00:00 GMT+8');
    assert.match(jobTime('2027-01-04T22:00:00Z', SG, now, SG), /^Tue,? 5 Jan 06:00 GMT\+8$/);
    assert.equal(jobTime('2027-01-01T22:00:00Z', 'UTC', now, 'UTC'), 'today 22:00 UTC');
});

test('a job in another time zone says its time there too', () => {
    assert.equal(jobTime('2027-01-01T22:00:00Z', SG, now, 'UTC'), 'today 22:00 UTC (06:00 Asia/Singapore)');
    // Another name for the same time is not another time.
    assert.equal(jobTime('2027-01-01T22:00:00Z', 'Asia/Manila', now, SG), 'tomorrow 06:00 GMT+8');
    // Summer time.
    assert.equal(jobTime('2027-07-01T05:00:00Z', 'Europe/London', new Date('2027-07-01T04:00:00Z'), 'Europe/London'), 'today 06:00 GMT+1');
});

test('the next run', () => {
    assert.equal(nextText({ next: '2027-01-01T22:00:00Z', timeZone: SG }, now, SG), 'Next run: tomorrow 06:00 GMT+8');
    const limited = (left) => nextText({ next: '2027-01-01T22:00:00Z', timeZone: SG, left }, now, SG);
    assert.equal(limited(1), 'Next run: tomorrow 06:00 GMT+8 - the last one');
    assert.equal(limited(2), 'Next run: tomorrow 06:00 GMT+8 - 2 runs left');
    assert.equal(nextText({ finished: true, timeZone: SG }, now, SG), 'Next run: none, finished');
    // A date that has passed this year must not look like a near one.
    assert.match(nextText({ next: '2027-12-31T22:00:00Z', timeZone: SG }, now, SG), /1 Jan 2028 06:00/);
    assert.equal(nextText({ paused: true, timeZone: SG }, now, SG), 'Next run: paused');
    assert.equal(nextText({ problem: 'prompt is missing' }, now, SG), 'Next run: none, its file has a mistake');
});

test('the last run', () => {
    const last = (l) => lastText({ timeZone: SG, last: { dueAt: '2026-12-31T22:00:00Z', ...l } }, now, SG);
    assert.equal(lastText({}, now, SG), 'Last run: none yet');
    assert.equal(lastText({ problem: 'prompt is missing' }, now, SG), '');
    assert.equal(last({ state: 'done', summary: '10 added' }), 'Last run: today 06:00 GMT+8 - 10 added');
    assert.equal(last({ state: 'done' }), 'Last run: today 06:00 GMT+8 - done');
    assert.equal(last({ state: 'running' }), 'Last run: today 06:00 GMT+8 - not finished yet');
    assert.equal(last({ state: 'skipped', error: 'more than 2 hours late' }), 'Last run: today 06:00 GMT+8 - skipped, more than 2 hours late');
    // Said as an alert, not twice.
    assert.equal(last({ state: 'failed', error: 'no memory' }), 'Last run: today 06:00 GMT+8 - failed');
});

test('alerts say what is wrong, and only then', () => {
    assert.deepEqual(alerts({ last: { state: 'done' }, note: 'waits' }), []);
    assert.deepEqual(alerts({ problem: 'prompt is missing' }), ['Prompt is missing.']);
    assert.deepEqual(alerts({ red: true, note: 'a run is overdue', last: { state: 'failed', error: 'no memory' } }), ['A run is overdue.', 'No memory.']);
    assert.deepEqual(alerts({ last: { state: 'running', warning: 'the agent may be signed out' } }), ['The agent may be signed out.']);
    assert.deepEqual(alerts({ last: { state: 'replaced', error: 'was not marked done' } }), []);
});

test('where it runs, and the question before deleting', () => {
    assert.equal(whereText({ where: 'ann/app@main' }), 'ann/app@main');
    assert.equal(whereText({ where: 'ann/app@side', model: 'opus' }), 'ann/app@side, opus');
    assert.equal(whereText({}), '');
    assert.equal(deleteQuestion({ name: 'x' }), 'Delete the scheduled job "x"? It will not run again.');
    assert.match(deleteQuestion({ name: 'x', last: { state: 'running' } }), /stays in its session/);
});
