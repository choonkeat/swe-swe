/**
 * Pure URL construction functions for terminal-ui.
 * All functions are side-effect free and take explicit parameters.
 * @module url-builder
 */

/**
 * Get the base URL from location object.
 * @param {{protocol: string, hostname: string, port: string}} location - Location-like object
 * @returns {string} Base URL (e.g., "https://example.com" or "http://localhost:8080")
 */
export function getBaseUrl(location) {
    const { protocol, hostname, port } = location;
    return port ? `${protocol}//${hostname}:${port}` : `${protocol}//${hostname}`;
}

/**
 * Build the shell session URL.
 * @param {{baseUrl: string, shellUUID: string, parentUUID: string, debug: boolean}} config - Shell URL config
 * @returns {string} Shell session URL
 */
export function buildShellUrl(config) {
    const { baseUrl, shellUUID, parentUUID, debug } = config;
    return buildSessionPageUrl(baseUrl, shellUUID, {
        assistant: 'shell',
        parent: parentUUID,
        debug,
    });
}

/**
 * Build the app preview base URL (path-based, same origin).
 * @param {string} baseUrl - The base URL of swe-swe-server
 * @param {string} sessionUUID - Session UUID
 * @returns {string|null} Preview proxy base URL, or null if no sessionUUID
 */
export function buildPreviewUrl(baseUrl, sessionUUID) {
    if (!sessionUUID) return null;
    return `${baseUrl}/proxy/${sessionUUID}/preview`;
}

/**
 * Build a proxy URL by combining the preview base with a target path.
 * @param {string} baseUrl - The base URL of swe-swe-server
 * @param {string} sessionUUID - Session UUID
 * @param {string} targetURL - The logical target URL (optional)
 * @returns {string|null} Proxy URL for use as iframe src, or null if no sessionUUID
 */
export function buildProxyUrl(baseUrl, sessionUUID, targetURL) {
    const base = buildPreviewUrl(baseUrl, sessionUUID);
    if (!base) return null;
    if (!targetURL) return base + '/';
    try {
        const parsed = new URL(targetURL);
        return base + parsed.pathname + parsed.search + parsed.hash;
    } catch {
        return base + (targetURL.startsWith('/') ? targetURL : '/' + targetURL);
    }
}

/**
 * Build the agent chat URL (path-based, same origin).
 * @param {string} baseUrl - The base URL of swe-swe-server
 * @param {string} sessionUUID - Session UUID
 * @returns {string|null} Agent chat proxy URL, or null if no sessionUUID
 */
export function buildAgentChatUrl(baseUrl, sessionUUID) {
    if (!sessionUUID) return null;
    return `${baseUrl}/proxy/${sessionUUID}/agentchat`;
}

/**
 * Features this swe-swe offers agent-chat, sent as features=a,b on its
 * iframe URL. aside: the Ask aside launch page /api/session/<uuid>/aside.
 */
export const AGENT_CHAT_FEATURES = ['aside'];

/**
 * Set the session links agent-chat reads from its iframe URL.
 * fork_session (this live session) enables the per-bubble "fork" button.
 * features lists the swe-swe pages agent-chat may link to; agent-chat hides a button whose feature is not listed, so an
 * older swe-swe (no features) never gets a link to a page it lacks.
 * @param {URL} u - The agent-chat iframe URL, modified in place
 * @param {string|null} sessionUUID - This session's UUID
 */
export function setAgentChatSessionParams(u, sessionUUID) {
    if (!sessionUUID) return;
    u.searchParams.set('fork_session', sessionUUID);
    u.searchParams.set('features', AGENT_CHAT_FEATURES.join(','));
}

/**
 * Build the files URL (path-based, same origin). This is the form that works
 * on a box where only the port serving this page is reachable.
 * @param {string} baseUrl - The base URL of swe-swe-server
 * @param {string} sessionUUID - Session UUID
 * @returns {string|null} Files proxy URL, or null if no sessionUUID
 */
export function buildFilesUrl(baseUrl, sessionUUID) {
    if (!sessionUUID) return null;
    return `${baseUrl}/proxy/${sessionUUID}/files`;
}

/**
 * Build the port-based preview URL (cross-origin, per-port).
 * @param {{protocol: string, hostname: string}} location - Location-like object
 * @param {number|null} previewProxyPort - The per-session preview proxy port
 * @returns {string|null} Port-based preview URL, or null if no port
 */
export function buildPortBasedPreviewUrl(location, previewProxyPort) {
    if (!previewProxyPort) return null;
    return `${location.protocol}//${location.hostname}:${previewProxyPort}`;
}

/**
 * Build the port-based agent chat URL (cross-origin, per-port).
 * @param {{protocol: string, hostname: string}} location - Location-like object
 * @param {number|null} agentChatProxyPort - The per-session agent chat proxy port
 * @returns {string|null} Port-based agent chat URL, or null if no port
 */
export function buildPortBasedAgentChatUrl(location, agentChatProxyPort) {
    if (!agentChatProxyPort) return null;
    return `${location.protocol}//${location.hostname}:${agentChatProxyPort}`;
}

/**
 * Build the port-based files URL (cross-origin, per-port).
 * @param {{protocol: string, hostname: string}} location - Location-like object
 * @param {number|null} filesProxyPort - The per-session files proxy port
 * @returns {string|null} Port-based files URL, or null if no port
 */
export function buildPortBasedFilesUrl(location, filesProxyPort) {
    if (!filesProxyPort) return null;
    return `${location.protocol}//${location.hostname}:${filesProxyPort}`;
}

/**
 * Build a port-based proxy URL by combining the port-based base with a target path.
 * @param {{protocol: string, hostname: string}} location - Location-like object
 * @param {number|null} previewProxyPort - The per-session preview proxy port
 * @param {string} targetURL - The logical target URL (optional)
 * @returns {string|null} Port-based proxy URL for use as iframe src, or null if no port
 */
export function buildPortBasedProxyUrl(location, previewProxyPort, targetURL) {
    const base = buildPortBasedPreviewUrl(location, previewProxyPort);
    if (!base) return null;
    if (!targetURL) return base + '/';
    try {
        const parsed = new URL(targetURL);
        return base + parsed.pathname + parsed.search + parsed.hash;
    } catch {
        return base + (targetURL.startsWith('/') ? targetURL : '/' + targetURL);
    }
}

/**
 * Decide whether the current page was loaded through the reverse tunnel.
 * Subdomain proxy URLs ("{port}.{publicHostname}") are only reachable when
 * the browser is actually talking to the tunnel host. When the same swe-swe
 * is reached directly (localhost, LAN IP, Tailscale name, etc.) the subdomain
 * form is unreachable, so callers should fall back to port-based / path-based
 * URLs. This is a function of HOW the page was loaded, not of whether the
 * server happens to be in tunnel mode.
 * @param {{hostname: string}} location - Location-like object
 * @param {string} publicHostname - Tunnel public hostname (e.g. "abc-tunnel.example.com"), or "" when not in tunnel mode
 * @returns {boolean} true when location.hostname is the tunnel host or a subdomain of it
 */
export function accessedViaTunnel(location, publicHostname) {
    if (!publicHostname) return false;
    const h = location.hostname;
    return h === publicHostname || h.endsWith('.' + publicHostname);
}

/**
 * Decide the Domain attribute for the swe-swe-theme cookie. The cookie is
 * host-scoped by default (empty Domain). In tunnel mode the per-port tabs
 * (Files, Preview, Agent Chat) live at "{port}.{publicHostname}" subdomains,
 * so a host-only cookie set on the apex is NOT sent to them -- md-serve on the
 * Files subdomain would then ignore the swe-swe theme and follow the OS
 * prefers-color-scheme. Returning publicHostname scopes the cookie to the
 * parent domain so every subdomain receives it, mirroring how the server
 * scopes the auth cookie (resolveCookieDomain in auth.go). Local mode
 * (localhost, LAN IP, Tailscale name, or any host that is not the tunnel host)
 * stays host-only -- a Domain there would be invalid or pointless.
 * @param {{hostname: string}} location - Location-like object
 * @param {string} publicHostname - Tunnel public hostname, or "" when not in tunnel mode
 * @returns {string} the Domain to stamp, or "" for a host-only cookie
 */
export function themeCookieDomain(location, publicHostname) {
    return accessedViaTunnel(location, publicHostname) ? publicHostname : '';
}

/**
 * Build the origin for a "{port}.{publicHostname}" address, keeping the port
 * the page itself was reached on.
 *
 * Behind swe-swe-tunnel the page is served on 443 (or 80), so location.port is
 * empty and the origin is just "{port}.{publicHostname}" -- unchanged. On a
 * wildcard box serving its own subdomains (--public-hostname), swe-swe-server
 * demuxes them on ITS OWN listener, which is typically :1977, so the port has
 * to survive or the browser would go to :80 and reach nothing.
 * @param {{protocol: string, port?: string}} location - Location-like object
 * @param {number} port - The leftmost label: the loopback port to reach
 * @param {string} publicHostname - Public hostname (e.g. "example.com")
 * @returns {string} Origin, e.g. "https://23000.example.com" or "http://23000.example.com:1977"
 */
export function buildSubdomainOrigin(location, port, publicHostname) {
    const suffix = location.port ? ':' + location.port : '';
    return `${location.protocol}//${port}.${publicHostname}${suffix}`;
}

/**
 * Build the subdomain-based preview URL for tunnel mode. When swe-swe runs
 * behind a reverse tunnel (SWE_PUBLIC_HOSTNAME / --public-hostname), browser
 * requests to "{port}.{publicHostname}" are demuxed by the tunnel server
 * and forwarded to the right session's target port. The raw target port is
 * the leftmost subdomain label -- proxyPortOffset does not apply.
 * @param {{protocol: string, port?: string}} location - Location-like object (protocol + port)
 * @param {number|null} targetPort - The per-session preview target port
 * @param {string} publicHostname - Public hostname (e.g. "abc-tunnel.example.com")
 * @returns {string|null} Subdomain preview URL, or null if either input is missing
 */
export function buildSubdomainPreviewUrl(location, targetPort, publicHostname) {
    if (!targetPort || !publicHostname) return null;
    return buildSubdomainOrigin(location, targetPort, publicHostname);
}

/**
 * Build the subdomain-based agent chat URL for tunnel mode. Same shape as
 * buildSubdomainPreviewUrl but for the agent-chat target port.
 * @param {{protocol: string, port?: string}} location - Location-like object (protocol + port)
 * @param {number|null} targetPort - The per-session agent chat target port
 * @param {string} publicHostname - Public hostname (e.g. "abc-tunnel.example.com")
 * @returns {string|null} Subdomain agent chat URL, or null if either input is missing
 */
export function buildSubdomainAgentChatUrl(location, targetPort, publicHostname) {
    if (!targetPort || !publicHostname) return null;
    return buildSubdomainOrigin(location, targetPort, publicHostname);
}

/**
 * Build the subdomain-based files URL for tunnel mode. Same shape as
 * buildSubdomainPreviewUrl but for the files target port.
 * @param {{protocol: string, port?: string}} location - Location-like object (protocol + port)
 * @param {number|null} targetPort - The per-session files target port
 * @param {string} publicHostname - Public hostname (e.g. "abc-tunnel.example.com")
 * @returns {string|null} Subdomain files URL, or null if either input is missing
 */
export function buildSubdomainFilesUrl(location, targetPort, publicHostname) {
    if (!targetPort || !publicHostname) return null;
    return buildSubdomainOrigin(location, targetPort, publicHostname);
}

/**
 * Build a subdomain-based proxy URL by combining the subdomain base with a
 * target path. Mirrors buildPortBasedProxyUrl semantics.
 * @param {{protocol: string}} location - Location-like object
 * @param {number|null} targetPort - The per-session preview target port
 * @param {string} publicHostname - Public hostname
 * @param {string} targetURL - The logical target URL (optional)
 * @returns {string|null} Subdomain proxy URL for use as iframe src, or null if missing input
 */
export function buildSubdomainProxyUrl(location, targetPort, publicHostname, targetURL) {
    const base = buildSubdomainPreviewUrl(location, targetPort, publicHostname);
    if (!base) return null;
    if (!targetURL) return base + '/';
    try {
        const parsed = new URL(targetURL);
        return base + parsed.pathname + parsed.search + parsed.hash;
    } catch {
        return base + (targetURL.startsWith('/') ? targetURL : '/' + targetURL);
    }
}

/**
 * Build a session page URL with canonical query param ordering.
 * Mirrors Go SessionPageQuery.Encode() -- keep both in sync.
 *
 * @param {string} baseUrl - Base URL (e.g. "http://localhost:8080")
 * @param {string} sessionUUID - Session UUID for the path segment
 * @param {{assistant: string, session?: string, name?: string, branch?: string, pwd?: string, parent?: string, debug?: boolean}} params
 * @returns {string} Full session page URL
 */
export function buildSessionPageUrl(baseUrl, sessionUUID, params) {
    const p = new URLSearchParams();
    if (params.assistant) p.set('assistant', params.assistant);
    if (params.session && params.session !== 'terminal') p.set('session', params.session);
    if (params.name) p.set('name', params.name);
    if (params.branch) p.set('branch', params.branch);
    if (params.pwd && params.pwd !== '/workspace') p.set('pwd', params.pwd);
    if (params.parent) p.set('parent', params.parent);
    if (params.debug) p.set('debug', '1');
    const qs = p.toString();
    return `${baseUrl}/session/${sessionUUID}${qs ? '?' + qs : ''}`;
}

/**
 * Get the debug query string.
 * @param {boolean} debugMode - Whether debug mode is enabled
 * @returns {string} Query string ("?debug=1" or "")
 */
export function getDebugQueryString(debugMode) {
    return debugMode ? '?debug=1' : '';
}

/**
 * Preview host-demux: translate a logical vhost host (as the user's compose
 * serves it) into a flat reachable DNS label. "app1.lvh.me:5000" under suffix
 * "lvh.me" becomes "app1-5000"; without a port it is just "app1". Only a single
 * label in front of the suffix is supported in v1 (nested "a.b.lvh.me" is
 * rejected). Returns null when the host is not under the given suffix.
 * @param {string} logicalHost - e.g. "app1.lvh.me" or "app1.lvh.me:5000"
 * @param {string} suffix - the logical vhost suffix, e.g. "lvh.me"
 * @returns {string|null} the reachable label, or null
 */
export function logicalToVhostLabel(logicalHost, suffix) {
    if (!logicalHost || !suffix) return null;
    let host = logicalHost;
    let port = '';
    const colon = host.lastIndexOf(':');
    if (colon >= 0) {
        port = host.slice(colon + 1);
        host = host.slice(0, colon);
    }
    const dotSuffix = '.' + suffix;
    if (!host.endsWith(dotSuffix)) return null;
    const name = host.slice(0, host.length - dotSuffix.length);
    // Flat labels only: the name must be a single DNS label (no dots).
    if (name === '' || name.includes('.')) return null;
    return port ? `${name}-${port}` : name;
}

/**
 * Build the browser-facing reachable origin for a vhost label. The per-session
 * listener at "{label}.{reach}:{proxyPort}" demuxes the leftmost label.
 * @param {string} label - reachable label, e.g. "app1-5000"
 * @param {string} reach - reach domain, e.g. "x.sslip.io" or "lvh.me"
 * @param {number} proxyPort - the preview proxy port, e.g. 23000
 * @param {string} protocol - location protocol, e.g. "http:" or "https:"
 * @returns {string|null} the origin, or null on missing input
 */
export function buildVhostPreviewUrl(label, reach, proxyPort, protocol) {
    if (!label || !reach || !proxyPort) return null;
    return `${protocol}//${label}.${reach}:${proxyPort}`;
}

/**
 * Parse a user-typed logical URL bar value into structured parts. Accepts an
 * optional scheme, a "{name}.{suffix}[:{port}]" host, and a trailing
 * path?query#hash. Returns null when the host is not under the suffix or is not
 * a single label in front of it.
 * @param {string} raw - e.g. "app1.lvh.me:5000/path?q#h"
 * @param {string} suffix - the logical vhost suffix, e.g. "lvh.me"
 * @returns {{logicalHost: string, port: number|null, label: string, pathSuffix: string}|null}
 */
export function parseLogicalInput(raw, suffix) {
    if (!raw || !suffix) return null;
    let rest = raw.trim();
    // Strip an optional scheme.
    const schemeIdx = rest.indexOf('://');
    if (schemeIdx >= 0) rest = rest.slice(schemeIdx + 3);
    // Split host[:port] from the path suffix at the first slash.
    let hostPort = rest;
    let pathSuffix = '/';
    const slash = rest.indexOf('/');
    if (slash >= 0) {
        hostPort = rest.slice(0, slash);
        pathSuffix = rest.slice(slash);
    }
    let host = hostPort;
    let port = null;
    const colon = hostPort.lastIndexOf(':');
    if (colon >= 0) {
        const portStr = hostPort.slice(colon + 1);
        host = hostPort.slice(0, colon);
        const n = parseInt(portStr, 10);
        if (Number.isNaN(n)) return null;
        port = n;
    }
    const label = logicalToVhostLabel(hostPort, suffix);
    if (label === null) return null;
    return { logicalHost: host, port, label, pathSuffix };
}

/**
 * Build the Files-pane URL for one path inside the workspace.
 *
 * md-serve renders a source file two ways: the bare path streams the raw
 * bytes, and `?pretty=1` returns the highlighted page. Its own directory
 * listing links files with `?pretty=1`, so a chat link that omits it lands
 * somewhere the user cannot reach by navigating. Directories, images and
 * markdown ignore the flag -- verified live against md-serve -- so it is
 * appended unconditionally rather than guessing which kind of entry this is
 * (agent-chat sends the path alone, with no such hint).
 *
 * A path ending in "/" is a folder, and also gets `listing=1`: md-serve opens
 * a folder holding an index.html as that page, but a chat link to a folder
 * means "show what's inside". A folder path without the trailing slash can't
 * be told apart from a file here, so it opens however md-serve decides.
 *
 * A path that already carries a query keeps it; only `pretty` (and `listing`
 * for a folder) is forced.
 *
 * @param {string} filesBase - Files pane base URL, no trailing slash
 * @param {string} path - Workspace-relative path, leading slashes optional
 * @param {string} [accent] - Session color, see filesAccent
 * @returns {string} URL that matches what the Files tab shows for that path
 */
export function buildFilesPathUrl(filesBase, path, accent) {
    const rel = String(path == null ? '' : path).replace(/^\/+/, '');
    const [pathname, ...queryParts] = rel.split('?');
    const params = new URLSearchParams(queryParts.join('?'));
    params.set('pretty', '1');
    if (pathname === '' || pathname.endsWith('/')) params.set('listing', '1');
    if (filesAccent(accent)) params.set('accent', filesAccent(accent));
    return `${filesBase}/${pathname}?${params.toString()}`;
}

/**
 * Build the URL the Files pane starts on: the workspace folder as a file
 * list. md-serve would otherwise open the folder's index.html as a page, and
 * an agent building a small web app writes exactly that file there. Only this
 * starting point asks for the list; folders the user clicks into open however
 * md-serve decides (page if they hold an index.html).
 *
 * @param {string} filesBase - Files pane base URL, no trailing slash
 * @param {string} [accent] - Session color, see filesAccent
 * @returns {string} Files pane start URL
 */
export function buildFilesHomeUrl(filesBase, accent) {
    const hex = filesAccent(accent);
    return `${filesBase}/?listing=1${hex ? `&accent=${hex}` : ''}`;
}

/**
 * The session color as md-serve's `accent` parameter wants it (rrggbb), or ''
 * for anything else. md-serve draws its Edit button in it and remembers it for
 * the rest of the pane's life, so only the URL the pane is given needs it.
 *
 * @param {string} [color] - e.g. "#7c3aed"
 * @returns {string}
 */
function filesAccent(color) {
    const m = /^#?([0-9a-f]{6})$/i.exec(color || '');
    return m ? m[1] : '';
}

/**
 * Build the same-origin path base for the Agent View (noVNC), mirroring
 * buildFilesUrl. This is the form that always works: it rides the very
 * connection that served the page, so it needs no extra port and no wildcard
 * DNS. swe-swe-server serves it from the main listener (registerVNCPathRoute).
 * @param {string} baseUrl - The base URL of swe-swe-server
 * @param {string} sessionUUID - Session UUID
 * @returns {string|null} Agent View base URL, or null if no sessionUUID
 */
export function buildVNCUrl(baseUrl, sessionUUID) {
    if (!sessionUUID) return null;
    return `${baseUrl}/proxy/${sessionUUID}/vnc`;
}

/**
 * Build the port-based Agent View base (cross-origin, per-port).
 * @param {{protocol: string, hostname: string}} location - Location-like object
 * @param {number|null} vncProxyPort - The per-session VNC proxy port
 * @returns {string|null} Port-based Agent View base, or null if no port
 */
export function buildPortBasedVNCUrl(location, vncProxyPort) {
    if (!vncProxyPort) return null;
    return `${location.protocol}//${location.hostname}:${vncProxyPort}`;
}

/**
 * Build the subdomain-based Agent View base for tunnel mode. Same shape as
 * buildSubdomainPreviewUrl but for the VNC proxy port.
 * @param {{protocol: string, port?: string}} location - Location-like object (protocol + port)
 * @param {number|null} targetPort - The per-session VNC proxy port
 * @param {string} publicHostname - Public hostname (e.g. "abc-tunnel.example.com")
 * @returns {string|null} Subdomain Agent View base, or null if either input is missing
 */
export function buildSubdomainVNCUrl(location, targetPort, publicHostname) {
    if (!targetPort || !publicHostname) return null;
    return buildSubdomainOrigin(location, targetPort, publicHostname);
}

/**
 * Turn a resolved Agent View base into the noVNC viewer URL.
 *
 * The query string differs per form because noVNC works out its own WebSocket
 * target from the page it is loaded in:
 *
 *   subdomain  the iframe origin IS the VNC origin, so host/port are omitted
 *              and noVNC derives both correctly.
 *   port       same hostname, different port: pass host= and port= explicitly
 *              so noVNC dials the right one however it parses its location.
 *   path       the iframe origin is the main page's, which is right for the
 *              WebSocket too -- but the socket does not live at the origin
 *              root, so path= points noVNC at the session's route.
 *
 * @param {object} opts
 * @param {string|null} opts.base - resolved base (no trailing slash)
 * @param {string} opts.mode - 'subdomain' | 'port' | 'path'
 * @param {{hostname: string}} [opts.location] - Location-like object
 * @param {string} [opts.sessionUUID] - Session UUID (path form only)
 * @param {number|null} [opts.vncProxyPort] - VNC proxy port (port form only)
 * @param {string} [opts.v] - cache-busting build stamp
 * @param {boolean} [opts.viewOnly] - for a guest, who can only watch
 * @returns {string|null} noVNC viewer URL, or null without a base
 */
export function buildVNCViewerUrl({ base, mode, location, sessionUUID, vncProxyPort, v, viewOnly }) {
    if (!base) return null;
    const common = 'reconnect=true&resize=scale&autoconnect=true';
    const vQs = (viewOnly ? '&view_only=1' : '') + (v ? '&v=' + v : '');
    if (mode === 'path') {
        return `${base}/vnc_lite.html?path=proxy/${sessionUUID}/vnc/websockify&${common}${vQs}`;
    }
    if (mode === 'port') {
        return `${base}/vnc_lite.html?host=${location.hostname}&port=${vncProxyPort}&${common}${vQs}`;
    }
    return `${base}/vnc_lite.html?${common}${vQs}`;
}
