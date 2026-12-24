/**
 * Unit tests for repo-list.js
 * Run with: node --test repo-list.test.js
 */

import { test } from 'node:test';
import assert from 'node:assert';
import { RECENCY_KEY, RECENCY_MAX, defaultRepo, loadRecency, recordUsage, repoOptions, shortRepoName, sortByRecency } from './repo-list.js';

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

test('options: the default workspace first, then repos by last use', () => {
    const got = repoOptions({
        workspaceRemoteURL: 'git@github.com:me/box.git', workspaceBranch: 'main',
        repos: [repo('a', 'git@github.com:me/a.git'), repo('b')],
    }, { '/repos/b/workspace': 1 });
    assert.deepStrictEqual(got, [
        { value: '', label: 'me/box' },
        { value: '/repos/b/workspace', label: 'b' },
        { value: '/repos/a/workspace', label: 'me/a' },
    ]);
});

test('the branch shows only when it is not main or master', () => {
    const labels = (data) => repoOptions(data, {}).map((o) => o.label);
    assert.deepStrictEqual(labels({
        workspaceRemoteURL: '', workspaceBranch: 'feat/x',
        repos: [repo('a', '', 'master'), repo('b', '', 'fix/y'), repo('c', '', ''), repo('d', '', 'detached HEAD')],
    }), ['Default workspace @ feat/x', 'a', 'b @ fix/y', 'c', 'd @ detached HEAD']);
});

test('two clones of one repo can be told apart', () => {
    const url = 'git@github.com:me/a.git';
    const labels = repoOptions({ workspaceRemoteURL: url, repos: [repo('a1', url), repo('a2', url, 'dev'), repo('b')] }, {}).map((o) => o.label);
    assert.deepStrictEqual(labels, ['me/a (default workspace)', 'me/a (a1)', 'me/a (a2) @ dev', 'b']);
});

test('no repo list still offers the default workspace', () => {
    assert.deepStrictEqual(repoOptions({}, {}), [{ value: '', label: 'Default workspace' }]);
    assert.deepStrictEqual(repoOptions({ repos: null }, {}), [{ value: '', label: 'Default workspace' }]);
});

test('the remembered repo is preselected while it is still there', () => {
    const options = repoOptions({ repos: [repo('a')] }, {});
    assert.equal(defaultRepo(options, '/repos/a/workspace'), '/repos/a/workspace');
    assert.equal(defaultRepo(options, '/repos/gone/workspace'), '');
    assert.equal(defaultRepo(options, null), '');
});
