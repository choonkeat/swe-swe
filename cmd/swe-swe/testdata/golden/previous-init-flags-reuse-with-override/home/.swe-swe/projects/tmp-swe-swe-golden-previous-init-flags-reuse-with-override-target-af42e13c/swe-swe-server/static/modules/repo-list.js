/**
 * Rules for listing this machine's repos, shared by the New Session dialog and
 * the homepage Assistant box: short names, recently used first, and which one
 * is preselected. Repo data comes from GET /api/repos.
 * @module repo-list
 */

/** path -> last-used epoch ms, per browser. */
export const RECENCY_KEY = 'swe-swe-repo-recency';
/** Cap, so paths of repos long since deleted don't pile up. */
export const RECENCY_MAX = 50;

/**
 * A short "org/repo" from a git remote URL, scp-style (git@host:org/repo.git)
 * or URL-style (https://host/org/repo.git).
 */
export function shortRepoName(url, fallback) {
    if (!url) return fallback || url;
    let s = url.trim().replace(/\.git$/, '');
    s = s.replace(/^[a-z][a-z0-9+.-]*:\/\//i, ''); // drop scheme://
    s = s.replace(/^[^@\/]+@/, '');                 // drop user@
    const path = s.replace(/^[^\/:]+[:\/]/, '');    // drop host and first separator
    const parts = path.split('/').filter(Boolean);
    return parts.slice(-2).join('/') || fallback || url;
}

// `storage` is localStorage, read inside the try: where storage is blocked,
// merely naming it throws.
export function loadRecency(storage) {
    try {
        return JSON.parse((storage || localStorage).getItem(RECENCY_KEY) || '{}') || {};
    } catch (e) {
        return {};
    }
}

export function recordUsage(path, now = Date.now(), storage = undefined) {
    if (!path) return;
    const rec = loadRecency(storage);
    rec[path] = now;
    const newest = Object.entries(rec).sort((a, b) => b[1] - a[1]).slice(0, RECENCY_MAX);
    try {
        (storage || localStorage).setItem(RECENCY_KEY, JSON.stringify(Object.fromEntries(newest)));
    } catch (e) { /* storage off or full */ }
}

/** Most recently used first; never-used repos keep the server's order. */
export function sortByRecency(repos, recency) {
    return repos.slice().sort((a, b) => (recency[b.path] || 0) - (recency[a.path] || 0));
}

/**
 * Rows of the Assistant box's repo / model menu, in the server's order (most
 * recent reply first).
 * @param {object[]} pairs - from GET /api/homepage/assistant/pairs
 * @returns {{value: string, label: string, detail: string, repo: string, agent: string}[]}
 */
export function pairOptions(pairs) {
    const last = (s) => s.split('/').pop();
    const rows = (pairs || []).map((p) => ({ ...p, full: shortRepoName(p.remoteURL, p.dirName) }));
    // The short name unless two repos would share it, then more of it.
    const repos = new Map(rows.map((r) => [r.repo, r]));
    const others = (r, name) => [...repos.values()].some((o) => o.repo !== r.repo && name(o) === name(r));
    return rows.map((r) => {
        let name = last(r.full);
        if (others(r, (o) => last(o.full))) name = r.full;
        if (others(r, (o) => o.full)) name = r.full + ' (' + r.dirName + ')';
        const branch = r.branch && r.branch !== 'main' && r.branch !== 'master' ? ' @ ' + r.branch : '';
        return { value: pairValue(r), label: name + ' / ' + r.agentName, detail: r.full + branch, repo: r.repo, agent: r.agent };
    });
}

export const pairValue = (p) => p.agent + ' ' + p.repo;
