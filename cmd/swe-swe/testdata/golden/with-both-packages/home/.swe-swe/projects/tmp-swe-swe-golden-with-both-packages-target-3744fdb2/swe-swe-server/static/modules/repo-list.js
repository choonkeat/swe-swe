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
 * The Assistant box's repo menu. Value '' is the default workspace.
 * @param {object} data - the /api/repos reply
 * @param {Object<string, number>} recency
 * @returns {{value: string, label: string}[]}
 */
export function repoOptions(data, recency) {
    const rows = [{
        value: '',
        name: shortRepoName(data.workspaceRemoteURL, 'Default workspace'),
        folder: 'default workspace',
        branch: data.workspaceBranch,
    }];
    for (const r of sortByRecency(data.repos || [], recency)) {
        rows.push({ value: r.path, name: shortRepoName(r.remoteURL, r.dirName), folder: r.dirName, branch: r.branch });
    }
    const count = {};
    for (const r of rows) count[r.name] = (count[r.name] || 0) + 1;
    return rows.map((r) => {
        let label = r.name;
        if (count[r.name] > 1) label += ' (' + r.folder + ')';
        if (r.branch && r.branch !== 'main' && r.branch !== 'master') label += ' @ ' + r.branch;
        return { value: r.value, label };
    });
}

/** The last repo picked here if it is still listed, else the default workspace. */
export function defaultRepo(options, last) {
    return options.some((o) => o.value === last) ? last : '';
}
