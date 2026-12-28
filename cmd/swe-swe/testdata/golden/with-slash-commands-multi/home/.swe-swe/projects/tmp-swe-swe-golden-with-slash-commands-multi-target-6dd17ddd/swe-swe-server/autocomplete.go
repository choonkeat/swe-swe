package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// autocompleteItem is a single autocomplete result with a value and optional hint.
type autocompleteItem struct {
	V string `json:"v"`
	H string `json:"h,omitempty"`
}

// autocompleteResponse is the structured response matching the agent-chat
// autocomplete API spec (see docs/autocomplete-api.md).
type autocompleteResponse struct {
	Results []autocompleteItem `json:"results"`
	HasMore bool               `json:"has_more,omitempty"`
}

// handleAutocompleteAPI handles POST /api/autocomplete/{sessionUUID}
// It returns slash command completions for the given session's agent.
func handleAutocompleteAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Parse session UUID from path: /api/autocomplete/{uuid}
	sessionUUID := strings.TrimPrefix(r.URL.Path, "/api/autocomplete/")
	if sessionUUID == "" {
		http.Error(w, "missing session UUID", http.StatusBadRequest)
		return
	}

	// Per-session key auth: the caller's key must belong to this very
	// session, so one session can never query another's autocomplete.
	if !sessionKeyMatchesPath(r, sessionUUID) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	sess, ok := sessions[sessionUUID]
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	var req struct {
		Type  string `json:"type"`
		Query string `json:"query"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	items := commandCompletions(sess.Assistant, sess.AssistantConfig.SlashCmdFormat, sess.WorkDir, req.Query)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(autocompleteResponse{Results: items})
}

// commandCompletions lists the slash commands and skills an agent has in
// workDir, best match for query first. It needs no session: the homepage's
// Assistant box asks before one exists.
func commandCompletions(assistant string, format SlashCommandFormat, workDir, query string) []autocompleteItem {
	systemDir, ext := slashCommandDirForAgent(assistant, format)
	if sharedRootOf(workDir) != "" {
		workDir = "" // may hold links that lead out of the shared session
	}

	// Self-heal project/worktree command projections before discovery. This keeps
	// Pi sessions compatible with existing projects that only have Claude-style
	// project slash commands checked in or symlinked from the base worktree.
	// Only runs when the agent has a slash command convention -- skills do not
	// need projection (they live in a single canonical store).
	if systemDir != "" || ext != "" {
		ensureProjectSlashCommandProjections(workDir)
	}

	// Collect commands from project-level and system-level directories.
	// Project-level commands come FIRST so they appear ahead of system
	// commands in the unranked (empty-query) order. For non-empty queries
	// sortAutocomplete reorders by match quality and this build order is
	// only a stable-sort tiebreaker, but for the empty-query case (and any
	// caller that displays results without re-ranking, e.g. the client-side
	// cache-extension path in agent-chat's app.js) this gives project-
	// specific commands the prominence users expect.
	type sourced struct {
		item autocompleteItem
		dir  string
	}
	var all []sourced
	projectDir := projectCommandDir(assistant, workDir)
	if projectDir != "" && projectDir != systemDir {
		for _, item := range discoverSlashCommands(projectDir, ext) {
			all = append(all, sourced{item, projectDir})
		}
	}
	if systemDir != "" {
		for _, item := range discoverSlashCommands(systemDir, ext) {
			all = append(all, sourced{item, systemDir})
		}
	}

	// Detect duplicate command names and annotate with source path
	counts := make(map[string]int)
	for _, s := range all {
		counts[s.item.V]++
	}
	home := os.Getenv("HOME")
	var items []autocompleteItem
	for _, s := range all {
		item := s.item
		if counts[item.V] > 1 {
			// Disambiguate: append source path to hint
			displayDir := s.dir
			if home != "" && strings.HasPrefix(displayDir, home) {
				displayDir = "~" + displayDir[len(home):]
			} else if workDir != "" && strings.HasPrefix(displayDir, workDir+"/") {
				displayDir = displayDir[len(workDir)+1:]
			}
			if item.H != "" {
				item.H = item.H + " -- " + displayDir
			} else {
				item.H = displayDir
			}
		}
		items = append(items, item)
	}

	// Skills are agent-agnostic: scan every known skills dir regardless of
	// the session's assistant. Project-level dirs are scanned first so they
	// win the dedup race; within each level, candidate dirs are scanned in
	// fixed order. Dedup is by directory name (the canonical handle): a
	// project skill dir named `foo` overrides a system skill dir also named
	// `foo`, while --with-skills installs (prefixed `<alias>-foo`) stay
	// distinct and never silently shadow each other. Skills whose name
	// collides with a slash command are still emitted -- the [skill] hint
	// prefix differentiates.
	seenSkills := make(map[string]bool)
	for _, d := range skillCandidateDirsProject(workDir) {
		for _, item := range discoverSkills(d) {
			if seenSkills[item.V] {
				continue
			}
			seenSkills[item.V] = true
			items = append(items, item)
		}
	}
	for _, d := range skillCandidateDirsSystem() {
		for _, item := range discoverSkills(d) {
			if seenSkills[item.V] {
				continue
			}
			seenSkills[item.V] = true
			items = append(items, item)
		}
	}

	items = filterAutocomplete(items, query)
	sortAutocomplete(items, query)
	if items == nil {
		items = []autocompleteItem{}
	}
	return items
}

// slashCommandDirForAgent returns the system-level slash command directory and
// file extension for the given agent type.
// The directory is under $HOME, not a fixed /home/app: in the container they
// are the same, but a dockerless server runs as the host user, and a fixed
// /home/app path meant its / menu never listed the bundled /swe-swe: commands.
func slashCommandDirForAgent(assistant string, format SlashCommandFormat) (dir string, ext string) {
	home := os.Getenv("HOME")
	if home == "" {
		home = "/home/app"
	}
	switch assistant {
	case "claude":
		return filepath.Join(home, ".claude", "commands"), "md"
	case "codex":
		return filepath.Join(home, ".codex", "prompts"), "md"
	case "opencode":
		return filepath.Join(home, ".config", "opencode", "command"), "md"
	case "gemini":
		return filepath.Join(home, ".gemini", "commands"), "toml"
	case "pi":
		return filepath.Join(home, ".pi", "agent", "prompts"), "md"
	default:
		if format == SlashCmdMD {
			return "", "md"
		}
		if format == SlashCmdTOML {
			return "", "toml"
		}
		return "", ""
	}
}

// projectCommandDir returns the project-level slash command directory for the
// given agent, based on the session's working directory. Returns "" if the
// agent has no project-level command convention or workDir is empty.
func projectCommandDir(assistant string, workDir string) string {
	if workDir == "" || sharedRootOf(workDir) != "" {
		return ""
	}
	switch assistant {
	case "claude":
		return filepath.Join(workDir, ".claude", "commands")
	case "codex":
		return filepath.Join(workDir, ".codex", "prompts")
	case "opencode":
		return filepath.Join(workDir, ".opencode", "command")
	case "gemini":
		return filepath.Join(workDir, ".gemini", "commands")
	case "pi":
		return filepath.Join(workDir, ".pi", "prompts")
	default:
		return ""
	}
}

// ensureProjectSlashCommandProjections creates best-effort project-local
// symlink projections from legacy Claude project commands to swe-swe's
// canonical project command store and Pi's project prompt directory. It is
// intentionally conservative: existing files/directories are never clobbered.
func ensureProjectSlashCommandProjections(workDir string) {
	if workDir == "" {
		return
	}
	claudeCommands := filepath.Join(workDir, ".claude", "commands")
	if info, err := os.Stat(claudeCommands); err != nil || !info.IsDir() {
		return
	}

	canonicalMD := filepath.Join(workDir, ".swe-swe", "commands", "md")
	ensureRelativeSymlinkIfMissing(canonicalMD, claudeCommands)

	// If canonicalMD already existed as a real directory, project that. If it was
	// absent, the helper above made it a symlink to .claude/commands.
	if info, err := os.Stat(canonicalMD); err != nil || !info.IsDir() {
		return
	}
	ensureRelativeSymlinkIfMissing(filepath.Join(workDir, ".pi", "prompts"), canonicalMD)
}

func ensureRelativeSymlinkIfMissing(linkPath, targetPath string) {
	if _, err := os.Lstat(linkPath); err == nil {
		return
	} else if !os.IsNotExist(err) {
		return
	}
	parent := filepath.Dir(linkPath)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return
	}
	relTarget, err := filepath.Rel(parent, targetPath)
	if err != nil {
		return
	}
	_ = os.Symlink(relTarget, linkPath)
}

// discoverSlashCommands scans a slash command directory and returns all
// commands with their descriptions. Supports two layouts:
//
//	commands/
//	  command.md            -> V="command"           (flat, no namespace)
//	  namespace/
//	    command.md          -> V="namespace:command"  (namespaced)
//
// Returns items with H=description extracted from file content.
func discoverSlashCommands(dir string, ext string) []autocompleteItem {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var items []autocompleteItem
	for _, entry := range entries {
		// Resolve symlinks before deciding dir-vs-file. The canonical swe-swe
		// command namespace is a SYMLINK (~/.claude/commands/swe-swe ->
		// ~/.swe-swe/commands/md/swe-swe), and os.ReadDir reports a
		// symlink-to-dir with IsDir()==false. Without following the link the
		// whole namespace is skipped, so no swe-swe:* command ever appears in
		// autocomplete for sessions that reach it through the system-level
		// store (every repo except one with a real project-level swe-swe dir).
		// os.Stat resolves the link the same way discoverSkills does.
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if info, err := os.Stat(filepath.Join(dir, entry.Name())); err == nil {
				isDir = info.IsDir()
			}
		}
		if isDir {
			// Namespaced: namespace/command.ext
			nsName := entry.Name()
			nsPath := filepath.Join(dir, nsName)
			subEntries, err := os.ReadDir(nsPath)
			if err != nil {
				continue
			}
			for _, sub := range subEntries {
				if sub.IsDir() {
					continue
				}
				name := sub.Name()
				if !strings.HasSuffix(name, "."+ext) {
					continue
				}
				cmdName := strings.TrimSuffix(name, "."+ext)
				fullName := nsName + ":" + cmdName

				content, err := os.ReadFile(filepath.Join(nsPath, name))
				hint := ""
				if err == nil {
					hint = extractDescription(string(content), ext)
				}
				items = append(items, autocompleteItem{V: fullName, H: hint})
			}
		} else {
			// Flat: command.ext (no namespace)
			name := entry.Name()
			if !strings.HasSuffix(name, "."+ext) {
				continue
			}
			cmdName := strings.TrimSuffix(name, "."+ext)

			content, err := os.ReadFile(filepath.Join(dir, name))
			hint := ""
			if err == nil {
				hint = extractDescription(string(content), ext)
			}
			items = append(items, autocompleteItem{V: cmdName, H: hint})
		}
	}
	return items
}

// extractDescription extracts the description from a slash command file.
// For .md files, it looks for YAML frontmatter: ---\ndescription: ...\n---
// For .toml files, it looks for: description = "..."
func extractDescription(content string, ext string) string {
	switch ext {
	case "md":
		return extractMDDescription(content)
	case "toml":
		return extractTOMLDescription(content)
	}
	return ""
}

func extractMDDescription(content string) string {
	if !strings.HasPrefix(content, "---\n") {
		return ""
	}
	end := strings.Index(content[4:], "\n---")
	if end < 0 {
		return ""
	}
	frontmatter := content[4 : 4+end]
	for _, line := range strings.Split(frontmatter, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "description:") {
			desc := strings.TrimPrefix(line, "description:")
			desc = strings.TrimSpace(desc)
			// Strip surrounding quotes if present
			desc = strings.Trim(desc, "\"'")
			return desc
		}
	}
	return ""
}

func extractTOMLDescription(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "description") {
			// description = "..."
			parts := strings.SplitN(line, "=", 2)
			if len(parts) != 2 {
				continue
			}
			val := strings.TrimSpace(parts[1])
			val = strings.Trim(val, "\"'")
			return val
		}
	}
	return ""
}

// skillCandidateDirsSystem returns the set of system-level skills directories
// scanned by handleAutocompleteAPI. Skills are agent-agnostic, so every
// known convention is included regardless of the session's assistant.
// ~/.swe-swe/skills is the canonical store populated by --with-skills clones.
func skillCandidateDirsSystem() []string {
	home := os.Getenv("HOME")
	if home == "" {
		home = "/home/app"
	}
	return []string{
		filepath.Join(home, ".swe-swe", "skills"),
		filepath.Join(home, ".claude", "skills"),
		filepath.Join(home, ".codex", "skills"),
		filepath.Join(home, ".gemini", "skills"),
		filepath.Join(home, ".opencode", "skills"),
		filepath.Join(home, ".pi", "skills"),
	}
}

// skillCandidateDirsProject returns the set of project-level skills
// directories scanned by handleAutocompleteAPI. Returns nil when workDir is
// empty. The order matches skillCandidateDirsSystem for predictability.
func skillCandidateDirsProject(workDir string) []string {
	if workDir == "" {
		return nil
	}
	return []string{
		filepath.Join(workDir, ".swe-swe", "skills"),
		filepath.Join(workDir, ".claude", "skills"),
		filepath.Join(workDir, ".codex", "skills"),
		filepath.Join(workDir, ".gemini", "skills"),
		filepath.Join(workDir, ".opencode", "skills"),
		filepath.Join(workDir, ".pi", "skills"),
	}
}

// discoverSkills scans a single skills directory for skill subdirectories
// containing SKILL.md. Each result uses the directory name as its canonical
// handle and a `[skill] <first-sentence>` description hint (from frontmatter)
// so callers can distinguish skills from slash commands.
//
// The directory name -- not the frontmatter `name:` -- is the handle because
// --with-skills installs flatten each skill into a uniquely-prefixed store dir
// (`<alias>-<skill>`). Keying on the dir name keeps those distinct and
// collision-free, so no installed skill is ever silently shadowed by another
// that happens to declare the same frontmatter `name:`.
//
// Expected layout: <dir>/<subdir>/SKILL.md. Layouts with deeper nesting
// (e.g. cloned repos with category subdirs like
// mattpocock/skills/engineering/<name>/SKILL.md) are flattened at install
// time by the entrypoint, so discoverSkills only needs to walk one level.
func discoverSkills(dir string) []autocompleteItem {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var items []autocompleteItem
	for _, entry := range entries {
		// Follow symlinks: --with-skills installs each skill as a symlink
		// into the canonical store, and os.ReadDir reports a symlink-to-dir
		// with IsDir()==false. os.Stat resolves the link so symlinked skills
		// are discovered the same as real directories.
		info, err := os.Stat(filepath.Join(dir, entry.Name()))
		if err != nil || !info.IsDir() {
			continue
		}
		skillFile := filepath.Join(dir, entry.Name(), "SKILL.md")
		content, err := os.ReadFile(skillFile)
		if err != nil {
			continue
		}
		_, desc := extractSkillFrontmatter(string(content))
		hint := "[skill]"
		if desc != "" {
			hint += " " + firstSentence(desc)
		}
		items = append(items, autocompleteItem{V: entry.Name(), H: hint})
	}
	return items
}

// extractSkillFrontmatter pulls the `name:` and `description:` fields out
// of YAML-style frontmatter at the start of a SKILL.md file. Returns empty
// strings when frontmatter is absent or the fields are missing.
func extractSkillFrontmatter(content string) (name, description string) {
	if !strings.HasPrefix(content, "---\n") {
		return "", ""
	}
	end := strings.Index(content[4:], "\n---")
	if end < 0 {
		return "", ""
	}
	frontmatter := content[4 : 4+end]
	for _, line := range strings.Split(frontmatter, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "name:"):
			v := strings.TrimSpace(strings.TrimPrefix(line, "name:"))
			name = strings.Trim(v, "\"'")
		case strings.HasPrefix(line, "description:"):
			v := strings.TrimSpace(strings.TrimPrefix(line, "description:"))
			description = strings.Trim(v, "\"'")
		}
	}
	return name, description
}

// firstSentence returns the leading sentence of s, including its terminator
// (`.`, `!`, or `?`). When s has no terminator the whole string is returned
// (trimmed). Used to shorten SKILL.md descriptions for the autocomplete
// hint, which is single-line and competes for vertical space with slash
// command hints.
func firstSentence(s string) string {
	for i, r := range s {
		if r == '.' || r == '!' || r == '?' {
			return strings.TrimSpace(s[:i+1])
		}
	}
	return strings.TrimSpace(s)
}

// filterAutocomplete filters autocomplete items by fuzzy matching the query
// against the value OR the hint (case-insensitive, greedy left-to-right).
// Hint matches are kept so users can discover commands by description text;
// sortAutocomplete then ranks value matches above hint-only matches.
func filterAutocomplete(items []autocompleteItem, query string) []autocompleteItem {
	if query == "" {
		return items
	}
	query = strings.ToLower(query)
	var result []autocompleteItem
	for _, item := range items {
		if fuzzyMatch(strings.ToLower(item.V), query) ||
			(item.H != "" && fuzzyMatch(strings.ToLower(item.H), query)) {
			result = append(result, item)
		}
	}
	return result
}

// fuzzyMatch returns true if all characters in query appear in s in order
// (greedy left-to-right, case already lowered by caller).
func fuzzyMatch(s, query string) bool {
	qi := 0
	for i := 0; i < len(s) && qi < len(query); i++ {
		if s[i] == query[qi] {
			qi++
		}
	}
	return qi == len(query)
}

// fuzzyMetrics performs a greedy left-to-right fuzzy match of query against s
// and returns (ok, longestRun, span) where:
//
//   - ok          = true if every query character was matched.
//   - longestRun  = length of the longest run of query characters that
//     happened to land on consecutive positions in s. This rewards
//     candidates where the query appears as a tight block -- e.g. query
//     "reboo" produces longestRun=5 for "swe-swe:reboot" but only 2 for
//     a scattered match.
//   - span        = last matched position minus first matched position + 1.
//     A tighter span means the match is concentrated.
//
// Callers should prefer larger longestRun first, then smaller span.
func fuzzyMetrics(s, query string) (ok bool, longestRun, span int) {
	qi := 0
	first := -1
	prevPos := -2
	curRun := 0
	for i := 0; i < len(s) && qi < len(query); i++ {
		if s[i] == query[qi] {
			if first < 0 {
				first = i
			}
			if i == prevPos+1 {
				curRun++
			} else {
				curRun = 1
			}
			if curRun > longestRun {
				longestRun = curRun
			}
			prevPos = i
			qi++
		}
	}
	if qi == len(query) {
		ok = true
		span = prevPos - first + 1
	}
	return
}

// sortAutocomplete stably sorts items by match quality against the query,
// best-first. Matching is performed against item.V first and, only if no
// value match exists, falls back to item.H. All value-match tiers rank
// strictly above all hint-match tiers, so a hint-only match is a discovery
// aid that never outranks a real value hit.
//
// Tiers (from best to worst):
//
//	5  value equals query
//	4  value has query as a prefix
//	3  value contains query as a contiguous substring
//	2  value fuzzy-matches (non-contiguous)
//	1  hint contains query as a contiguous substring
//	0  hint fuzzy-matches only
//
// Within a tier, ranking is by (longestRun desc, span asc, length asc).
// longestRun is the longest block of query characters that landed on
// consecutive positions in the matched field -- a candidate where "reboo"
// appears as a tight 5-char run beats one where the same 5 characters are
// sparsely scattered, even if the sparse match starts earlier. span is
// the distance from the first to the last matched character, so tighter
// matches win ties. Overall field length is only the final fallback.
func sortAutocomplete(items []autocompleteItem, query string) {
	if len(items) < 2 || query == "" {
		return
	}
	q := strings.ToLower(query)
	qLen := len(q)
	score := func(it autocompleteItem) (tier, longestRun, span, length int) {
		lv := strings.ToLower(it.V)
		length = len(it.V)
		// Value tiers
		if lv == q {
			return 5, qLen, qLen, length
		}
		if strings.HasPrefix(lv, q) {
			return 4, qLen, qLen, length
		}
		if strings.Contains(lv, q) {
			return 3, qLen, qLen, length
		}
		if ok, run, sp := fuzzyMetrics(lv, q); ok {
			return 2, run, sp, length
		}
		// Hint tiers
		if it.H == "" {
			return 0, 0, 0, length
		}
		lh := strings.ToLower(it.H)
		if strings.Contains(lh, q) {
			return 1, qLen, qLen, length
		}
		if ok, run, sp := fuzzyMetrics(lh, q); ok {
			return 0, run, sp, length
		}
		return 0, 0, 0, length
	}
	sort.SliceStable(items, func(i, j int) bool {
		ti, ri, si, li := score(items[i])
		tj, rj, sj, lj := score(items[j])
		if ti != tj {
			return ti > tj
		}
		if ri != rj {
			return ri > rj // longer run first
		}
		if si != sj {
			return si < sj // tighter span first
		}
		return li < lj // shorter length as final fallback
	})
}
