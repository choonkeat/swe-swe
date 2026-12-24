/**
 * Unit tests for repo-list.js
 * Run with: node --test repo-list.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { RECENCY_KEY, RECENCY_MAX, loadRecency, pairOptions, recordUsage, shortRepoName, sortByRecency } from './repo-list.js';

function memoryStorage(init = {}) {
    const m = new Map(Object.entries(init));
    return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)) };
}
const noStorage = { getItem() { throw new Error('off'); }, setItem() { throw new Error('off'); } };
const repo = (dirName, remoteURL = '', branch = 'main') => ({ path: '/repos/' + dirName + '/workspace', dirName, remoteURL, branch });

test('short names come from the last two parts of the remote', () => {
    assert.equal(shortRepoName('git@github.com:a/b.git', 'x'), 'a/b');
    assert.equal(shortRepoName('https://user@gitlab.com/g/sub/b.git', 'x'), 'sub/b');
    assert.equal(shortRepoName('', 'x'), 'x');
});

test('recently used repos come first, the rest keep the server order', () => {
    const list = [repo('a'), repo('b'), repo('c'), repo('d')];
    const sorted = sortByRecency(list, { '/repos/c/workspace': 5, '/repos/d/workspace': 9 });
    assert.deepStrictEqual(sorted.map((r) => r.dirName), ['d', 'c', 'a', 'b']);
    assert.equal(list[0].dirName, 'a', 'the input is not reordered');
});

test('recording a use survives a reload, is capped, and needs no storage', () => {
    const s = memoryStorage();
    for (let i = 0; i <= RECENCY_MAX; i++) recordUsage('/r' + i, i + 1, s);
    const rec = loadRecency(s);
    assert.equal(Object.keys(rec).length, RECENCY_MAX);
    assert.equal(rec['/r0'], undefined, 'the oldest is dropped');
    assert.equal(rec['/r' + RECENCY_MAX], RECENCY_MAX + 1);
    recordUsage('', 1, s);
    assert.equal(loadRecency(s)[''], undefined);
    recordUsage('/r', 1, noStorage);
    assert.deepStrictEqual(loadRecency(noStorage), {});
    assert.deepStrictEqual(loadRecency(memoryStorage({ [RECENCY_KEY]: 'not json' })), {});
});

test('pairs: short names, longer only where two repos would look alike', () => {
    const pair = (repo, remoteURL, agent = 'claude', branch = 'main') =>
        ({ repo: '/repos/' + repo + '/workspace', dirName: repo, remoteURL, agent, agentName: agent.toUpperCase(), branch });
    const show = (...pairs) => pairOptions(pairs).map((o) => o.label + ' | ' + o.detail);
    assert.deepStrictEqual(show(pair('x', 'git@h:me/box.git'), pair('x', 'git@h:me/box.git', 'codex'), pair('notes', '', 'claude', 'wip')),
        ['box / CLAUDE | me/box', 'box / CODEX | me/box', 'notes / CLAUDE | notes @ wip']);
    assert.deepStrictEqual(show(pair('x', 'git@h:me/box.git'), pair('y', 'git@h:you/box.git')),
        ['me/box / CLAUDE | me/box', 'you/box / CLAUDE | you/box']);
    assert.deepStrictEqual(show(pair('x', 'git@h:me/box.git'), pair('y', 'git@h:me/box.git')),
        ['me/box (x) / CLAUDE | me/box', 'me/box (y) / CLAUDE | me/box']);
    assert.deepStrictEqual(pairOptions(null), []);
    const [o] = pairOptions([pair('x', '')]);
    assert.deepStrictEqual([o.repo, o.agent], ['/repos/x/workspace', 'claude']);
});
