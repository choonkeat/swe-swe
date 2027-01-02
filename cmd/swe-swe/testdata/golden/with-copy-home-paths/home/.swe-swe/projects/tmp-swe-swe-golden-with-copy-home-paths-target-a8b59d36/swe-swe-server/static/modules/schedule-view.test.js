import { test } from 'node:test';
import assert from 'node:assert/strict';
import { jobTime, zoneName, nextText, lastText, alerts, whereText, deleteQuestion } from './schedule-view.js';

const SG = 'Asia/Singapore';
const now = new Date('2027-01-01T10:00:00Z'); // 18:00 in Singapore

test('times are in the time zone of the job', () => {
    assert.equal(jobTime('2027-01-01T22:00:00Z', SG, now), 'tomorrow 06:00');
    assert.equal(jobTime('2027-01-01T22:00:00Z', 'UTC', now), 'today 22:00');
    assert.equal(jobTime('2026-12-31T00:00:00Z', SG, now), 'yesterday 08:00');
    assert.equal(jobTime('2027-01-01T16:00:00Z', SG, now), 'tomorrow 00:00');
    assert.match(jobTime('2027-01-04T22:00:00Z', SG, now), /^Tue,? 5 Jan 06:00$/);
    assert.equal(zoneName(SG), 'Singapore time');
    assert.equal(zoneName('America/New_York'), 'New York time');
    assert.equal(zoneName('UTC'), 'UTC');
});

test('the next run', () => {
    assert.equal(nextText({ next: '2027-01-01T22:00:00Z', timeZone: SG }, now), 'Next run tomorrow 06:00, Singapore time');
    assert.equal(nextText({ paused: true, timeZone: SG }, now), 'Paused');
    assert.equal(nextText({ problem: 'prompt is missing' }, now), 'Not running: its file has a mistake');
});

test('the last run', () => {
    const last = (l) => lastText({ timeZone: SG, last: { dueAt: '2026-12-31T22:00:00Z', ...l } }, now);
    assert.equal(lastText({}, now), '');
    assert.equal(last({ state: 'done', summary: '10 added' }), 'Last run today 06:00: done. 10 added');
    assert.equal(last({ state: 'running' }), 'Last run today 06:00: not finished yet');
    assert.equal(last({ state: 'skipped', error: 'more than 2 hours late' }), 'Last run today 06:00: skipped. more than 2 hours late');
    // Said as an alert, not twice.
    assert.equal(last({ state: 'failed', error: 'no memory' }), 'Last run today 06:00: failed');
});

test('alerts say what is wrong, and only then', () => {
    assert.deepEqual(alerts({ last: { state: 'done' }, note: 'waits' }), []);
    assert.deepEqual(alerts({ problem: 'prompt is missing' }), ['Prompt is missing.']);
    assert.deepEqual(alerts({ red: true, note: 'a run is overdue', last: { state: 'failed', error: 'no memory' } }), ['A run is overdue.', 'No memory.']);
    assert.deepEqual(alerts({ last: { state: 'running', warning: 'the agent may be signed out' } }), ['The agent may be signed out.']);
    assert.deepEqual(alerts({ last: { state: 'replaced', error: 'was not marked done' } }), []);
});

test('where it runs, and the question before deleting', () => {
    assert.equal(whereText({ repo: '/workspace' }), '/workspace');
    assert.equal(whereText({ repo: '/workspace', branch: 'side', model: 'opus' }), '/workspace@side, opus');
    assert.equal(whereText({}), '');
    assert.equal(deleteQuestion({ name: 'x' }), 'Delete the scheduled job "x"? It will not run again.');
    assert.match(deleteQuestion({ name: 'x', last: { state: 'running' } }), /stays in its session/);
});
