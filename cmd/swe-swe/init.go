package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	iofs "io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

//go:embed all:templates
var assets embed.FS

//go:embed all:slash-commands
var slashCommandsFS embed.FS

// writeBundledSlashCommands extracts bundled slash commands to the destination directory.
// If ext is non-empty, only files with that extension are copied.
func writeBundledSlashCommands(destDir string, ext string) error {
	return iofs.WalkDir(slashCommandsFS, "slash-commands", func(path string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		// Get relative path from slash-commands/
		relPath := strings.TrimPrefix(path, "slash-commands/")
		if relPath == "" {
			return nil // Skip root
		}

		destPath := filepath.Join(destDir, relPath)

		if d.IsDir() {
			return os.MkdirAll(destPath, 0755)
		}

		// Skip non-command files (like README.adoc)
		fileExt := filepath.Ext(path)
		if fileExt != ".md" && fileExt != ".toml" {
			return nil
		}

		// Filter by extension if specified
		if ext != "" && fileExt != ext {
			return nil
		}

		// Read embedded file
		content, err := slashCommandsFS.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading embedded %s: %w", path, err)
		}

		// Create parent directory if needed
		if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
			return fmt.Errorf("creating directory for %s: %w", destPath, err)
		}

		// Write file
		if err := os.WriteFile(destPath, content, 0644); err != nil {
			return fmt.Errorf("writing %s: %w", destPath, err)
		}

		return nil
	})
}

// installBundledSlashCommands writes swe-swe's bundled slash commands once to a
// canonical swe-swe-owned store, then projects that store into each agent's
// native command directory using relative symlinks that work both on the host
// metadata tree and inside the /home/app container mount.
func installBundledSlashCommands(homeDir string) error {
	return installBundledSlashCommandsFor(homeDir, nil)
}

// installBundledSlashCommandsFor is installBundledSlashCommands limited to the
// given agents' command directories (nil means every agent). The container's
// home is swe-swe's own, so it gets all of them; a dockerless install writes
// into the host user's real home, where creating ~/.gemini and friends for
// agents the user never picked would be clutter.
func installBundledSlashCommandsFor(homeDir string, agents []string) error {
	wanted := func(agent string) bool {
		if agents == nil {
			return true
		}
		for _, a := range agents {
			if a == agent {
				return true
			}
		}
		return false
	}
	mdDir := filepath.Join(homeDir, ".swe-swe", "commands", "md")
	tomlDir := filepath.Join(homeDir, ".swe-swe", "commands", "toml")
	// Prune before seeding: the swe-swe/ subdirs are the swe-swe-owned bundle
	// (runtime edits are already clobbered by the overwrite below). Overwrite
	// alone strands commands a newer bundle renamed or removed, leaving stale
	// entries in every agent's autocomplete forever.
	for _, ownedDir := range []string{filepath.Join(mdDir, "swe-swe"), filepath.Join(tomlDir, "swe-swe")} {
		if err := os.RemoveAll(ownedDir); err != nil {
			return fmt.Errorf("pruning stale bundled commands in %s: %w", ownedDir, err)
		}
	}
	if err := writeBundledSlashCommands(mdDir, ".md"); err != nil {
		return err
	}
	if err := writeBundledSlashCommands(tomlDir, ".toml"); err != nil {
		return err
	}

	mdSweSweDir := filepath.Join(mdDir, "swe-swe")
	tomlSweSweDir := filepath.Join(tomlDir, "swe-swe")
	projections := []struct {
		agent  string
		link   string
		target string
	}{
		{"claude", filepath.Join(homeDir, ".claude", "commands", "swe-swe"), mdSweSweDir},
		{"codex", filepath.Join(homeDir, ".codex", "prompts", "swe-swe"), mdSweSweDir},
		{"opencode", filepath.Join(homeDir, ".config", "opencode", "command", "swe-swe"), mdSweSweDir},
		{"gemini", filepath.Join(homeDir, ".gemini", "commands", "swe-swe"), tomlSweSweDir},
	}
	for _, projection := range projections {
		if !wanted(projection.agent) {
			continue
		}
		if err := ensureRelativeSymlink(projection.link, projection.target); err != nil {
			return err
		}
	}
	if !wanted("pi") {
		return nil
	}
	// pi cannot use a directory projection (see projectFlatPromptLinks).
	return projectFlatPromptLinks(
		filepath.Join(homeDir, ".pi", "agent", "prompts"),
		mdSweSweDir,
		sweSwePromptPrefix,
	)
}

// sweSwePromptPrefix namespaces swe-swe's bundled commands inside a prompt
// directory that is shared with other sources. pi has no directory-based
// namespacing, so the group name has to live in the filename: /swe-swe-setup
// rather than /swe-swe:setup.
const sweSwePromptPrefix = "swe-swe-"

// projectFlatPromptLinks mirrors every .md in targetDir into linkDir as an
// individual symlink named <prefix><command>.md, and prunes prefixed symlinks
// that targetDir no longer provides.
//
// pi's prompt loader is deliberately non-recursive: loadTemplatesFromDir reads
// only loose .md entries in the prompts directory and skips every subdirectory,
// symlinked or not. The directory projection every other agent gets is
// therefore invisible to pi -- the entire bundle silently never loads, with no
// diagnostic. pi does resolve symlinks that point at files, so the projection
// has to be flat and per-file.
func projectFlatPromptLinks(linkDir, targetDir, prefix string) error {
	if err := os.MkdirAll(linkDir, 0755); err != nil {
		return fmt.Errorf("creating prompt link dir %s: %w", linkDir, err)
	}

	// Prune first, so a command a newer bundle renamed or removed does not
	// linger in pi's autocomplete forever. Only prefixed symlinks are touched:
	// a real file under the same name is someone else's and is left alone.
	existing, err := os.ReadDir(linkDir)
	if err != nil {
		return fmt.Errorf("reading prompt link dir %s: %w", linkDir, err)
	}
	for _, entry := range existing {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".md") {
			continue
		}
		linkPath := filepath.Join(linkDir, name)
		info, err := os.Lstat(linkPath)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			log.Printf("init: preserving %s (not a swe-swe symlink)", linkPath)
			continue
		}
		if err := os.Remove(linkPath); err != nil {
			return fmt.Errorf("pruning stale prompt link %s: %w", linkPath, err)
		}
	}

	// The pre-flat design projected the whole bundle as one directory symlink
	// here. pi never read it, so it is dead weight that would double every
	// command if a future pi learned to recurse.
	legacyDirLink := filepath.Join(linkDir, strings.TrimSuffix(prefix, "-"))
	if info, err := os.Lstat(legacyDirLink); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(legacyDirLink); err != nil {
			return fmt.Errorf("removing legacy directory projection %s: %w", legacyDirLink, err)
		}
		log.Printf("init: removed legacy directory projection %s (pi does not read subdirectories)", legacyDirLink)
	}

	commands, err := os.ReadDir(targetDir)
	if err != nil {
		return fmt.Errorf("reading bundled commands %s: %w", targetDir, err)
	}
	for _, command := range commands {
		name := command.Name()
		if command.IsDir() || !strings.HasSuffix(name, ".md") {
			continue
		}
		linkPath := filepath.Join(linkDir, prefix+name)
		if info, err := os.Lstat(linkPath); err == nil && info.Mode()&os.ModeSymlink == 0 {
			log.Printf("init: preserving %s (not a swe-swe symlink)", linkPath)
			continue
		}
		relTarget, err := filepath.Rel(linkDir, filepath.Join(targetDir, name))
		if err != nil {
			return fmt.Errorf("computing relative symlink from %s to %s: %w", linkPath, name, err)
		}
		if err := os.Symlink(relTarget, linkPath); err != nil {
			return fmt.Errorf("creating symlink %s -> %s: %w", linkPath, relTarget, err)
		}
	}
	return nil
}

func ensureRelativeSymlink(linkPath, targetPath string) error {
	parent := filepath.Dir(linkPath)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return fmt.Errorf("creating symlink parent %s: %w", parent, err)
	}
	relTarget, err := filepath.Rel(parent, targetPath)
	if err != nil {
		return fmt.Errorf("computing relative symlink from %s to %s: %w", linkPath, targetPath, err)
	}

	info, err := os.Lstat(linkPath)
	if err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			// Existing path is a real file/dir, not a symlink. Legacy installs
			// (pre-symlink design) left swe-swe's own projections here as real
			// dirs; the old guard then skipped them forever, freezing stale
			// commands even though init faithfully refreshes the canonical store
			// every run. Migrate a swe-swe-managed dir to a symlink so updates
			// propagate, but never clobber a dir holding user-owned files.
			managed, reason := isManagedProjection(linkPath, targetPath)
			if !managed {
				log.Printf("init: preserving %s (not a swe-swe-managed projection: %s)", linkPath, reason)
				return nil
			}
			// Log any files that the symlink will not reproduce -- swe-swe's own
			// leftovers from older bundles (renamed/removed commands, the README
			// marker). Silent truncation is how the freeze bug hid for weeks.
			if entries, derr := os.ReadDir(linkPath); derr == nil {
				for _, entry := range entries {
					if _, serr := os.Stat(filepath.Join(targetPath, entry.Name())); serr != nil {
						log.Printf("init: dropping stale swe-swe file %s during migration", filepath.Join(linkPath, entry.Name()))
					}
				}
			}
			if err := os.RemoveAll(linkPath); err != nil {
				return fmt.Errorf("removing stale managed projection %s: %w", linkPath, err)
			}
			log.Printf("init: migrated swe-swe-managed dir %s to symlink -> %s", linkPath, relTarget)
		} else {
			current, err := os.Readlink(linkPath)
			if err != nil {
				return fmt.Errorf("reading symlink %s: %w", linkPath, err)
			}
			if current == relTarget {
				return nil
			}
			if err := os.Remove(linkPath); err != nil {
				return fmt.Errorf("replacing symlink %s: %w", linkPath, err)
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking symlink %s: %w", linkPath, err)
	}

	if err := os.Symlink(relTarget, linkPath); err != nil {
		return fmt.Errorf("creating symlink %s -> %s: %w", linkPath, relTarget, err)
	}
	return nil
}

// isManagedProjection reports whether linkPath is a swe-swe-owned projection
// directory that is safe to migrate to a symlink into the canonical store at
// targetPath. A directory qualifies when it is flat (no subdirectories) and
// shows a swe-swe ownership signal: it holds swe-swe's README.adoc marker, or
// at least one file whose name matches a current bundled command in the store.
// Such a dir is swe-swe-generated even when it also carries renamed/removed
// commands from older bundles (those stale leftovers are dropped on migration,
// which is correct). A directory with no swe-swe signal -- e.g. one holding
// only a user's own command -- is preserved. The returned reason explains a
// non-managed verdict for logging.
func isManagedProjection(linkPath, targetPath string) (bool, string) {
	entries, err := os.ReadDir(linkPath)
	if err != nil {
		return false, fmt.Sprintf("cannot read dir: %v", err)
	}
	signal := false
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			return false, fmt.Sprintf("contains subdirectory %q", name)
		}
		if isSweSweReadme(filepath.Join(linkPath, name)) {
			signal = true
			continue
		}
		if _, err := os.Stat(filepath.Join(targetPath, name)); err == nil {
			signal = true
		}
	}
	if !signal {
		return false, "no swe-swe-owned files (README marker or bundled command name) present"
	}
	return true, ""
}

// isSweSweReadme reports whether path is swe-swe's generated README marker --
// a file named README.adoc whose contents identify it as swe-swe's. Used as one
// ownership signal when deciding whether a real dir is safe to migrate.
func isSweSweReadme(path string) bool {
	if filepath.Base(path) != "README.adoc" {
		return false
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(string(content), "swe-swe Bundled Slash Commands")
}

// allAgents lists all available AI agents that can be installed
var allAgents = []string{"claude", "gemini", "codex", "aider", "goose", "opencode", "pi"}

// SlashCommandsRepo represents a git repository to clone for slash commands
type SlashCommandsRepo struct {
	Alias string `json:"alias"` // "ck" or derived "choonkeat/slash-commands"
	URL   string `json:"url"`   // "https://github.com/choonkeat/slash-commands.git"
}

// SkillsRepo represents a git repository to clone for skills (Anthropic-style
// SKILL.md directories). Same shape as SlashCommandsRepo: clones land in
// /tmp/skills/<alias>/ at build time and the entrypoint symlinks each
// <alias>/skills/<name>/ into the canonical ~/.swe-swe/skills/<alias>-<name>/.
type SkillsRepo struct {
	Alias string `json:"alias"` // "eng" or derived "mattpocock/skills"
	URL   string `json:"url"`   // "https://github.com/mattpocock/skills.git"
}

// InitConfig stores the configuration used to initialize a project.
// This is saved to init.json and used by --previous-init-flags=reuse.
type InitConfig struct {
	Agents              []string            `json:"agents"`
	AptPackages         string              `json:"aptPackages,omitempty"`
	NpmPackages         string              `json:"npmPackages,omitempty"`
	WithDocker          bool                `json:"withDocker,omitempty"`
	SlashCommands       []SlashCommandsRepo `json:"slashCommands,omitempty"`
	Skills              []SkillsRepo        `json:"skills,omitempty"`
	SSL                 string              `json:"ssl,omitempty"`
	Email               string              `json:"email,omitempty"`
	PreviewPorts        string              `json:"previewPorts,omitempty"`
	PublicPorts         string              `json:"publicPorts,omitempty"`
	CopyHomePaths       []string            `json:"copyHomePaths,omitempty"`
	ReposDir            string              `json:"reposDir,omitempty"`
	TerminalFontSize    int                 `json:"terminalFontSize,omitempty"`
	TerminalFontFamily  string              `json:"terminalFontFamily,omitempty"`
	StatusBarFontSize   int                 `json:"statusBarFontSize,omitempty"`
	StatusBarFontFamily string              `json:"statusBarFontFamily,omitempty"`
	HostUID             int                 `json:"hostUID,omitempty"`
	HostGID             int                 `json:"hostGID,omitempty"`
	ProxyPortOffset     int                 `json:"proxyPortOffset,omitempty"`
	DockerfileOnly      bool                `json:"-"` // computed: true when SSL=="no" && no tunnel
	Dockerless          bool                `json:"-"` // mode flag: host-native, no Docker (marker file written separately)
	// Runtime is the unified deployment mode (container /
	// container-with-docker-socket / host). WithDocker above is still written
	// for one release cycle so an older CLI can read a newer init.json.
	Runtime string `json:"runtime,omitempty"`
	// WithoutMCP is MCP-less mode (host runtime only): no agent MCP config is
	// written and `swe-swe up` exports SWE_MCP_LESS=1 so the server runs the
	// mcp-cli-proxy fleet and the agent uses the `mcp` CLI.
	WithoutMCP bool `json:"withoutMCP,omitempty"`
	// WithMCPApps opts in to MCP Apps (tool pages): swe-swe tells MCP servers
	// it can show pages. Off by default. Today it takes effect only with
	// --without-mcp (the mcp-cli-proxy fleet runs with --advertise-ui);
	// native-MCP sessions ignore it until agent-chat ships `wrap`.
	WithMCPApps      bool   `json:"withMCPApps,omitempty"`
	TunnelServerURL  string `json:"tunnelServerURL,omitempty"`
	TunnelUnique     string `json:"tunnelUnique,omitempty"`
	TunnelClientCert string `json:"tunnelClientCert,omitempty"`
	TunnelLocalPorts bool   `json:"tunnelLocalPorts,omitempty"`
	// SinglePort records that this box is reachable on SWE_PORT and nothing
	// else. The generated compose then publishes only that port and defaults
	// SWE_SINGLE_PORT=1, so swe-swe-server binds no per-session proxy
	// listeners and every pane is served from the one listener.
	SinglePort bool `json:"singlePort,omitempty"`
	CLIVersion       string `json:"cliVersion,omitempty"`
}

// saveInitConfig writes the init configuration to init.json
func saveInitConfig(sweDir string, config InitConfig) error {
	config.CLIVersion = Version
	normalizeRuntimeForSave(&config)
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal init config: %w", err)
	}
	configPath := filepath.Join(sweDir, "init.json")
	if err := os.WriteFile(configPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write init config: %w", err)
	}
	return nil
}

// loadInitConfig reads the init configuration from init.json
func loadInitConfig(sweDir string) (InitConfig, error) {
	configPath := filepath.Join(sweDir, "init.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		return InitConfig{}, fmt.Errorf("failed to read init config: %w", err)
	}
	var config InitConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return InitConfig{}, fmt.Errorf("failed to parse init config: %w", err)
	}
	normalizeRuntimeForLoad(&config, isDockerlessProject(sweDir))
	return config, nil
}

// normalizeRuntimeForSave makes `runtime` the single input to what gets
// written: the legacy `withDocker` key is derived from it, never an
// independent value, so the two cannot drift apart in a file. Configs built
// before Runtime existed (or by a caller that only set the booleans) get a
// Runtime derived from them first.
//
// Dockerless stays json:"-" -- `runtime: "host"` is its representation in the
// file, and the .swe-swe mode marker remains the single thing `swe-swe up`
// dispatches on.
func normalizeRuntimeForSave(config *InitConfig) {
	if config.Runtime == "" {
		config.Runtime = runtimeFromLegacy(config.WithDocker, config.Dockerless)
	}
	config.WithDocker = runtimeWithDocker(config.Runtime)
}

// normalizeRuntimeForLoad backfills Runtime for an init.json written before the
// field existed, so no caller has to special-case the empty string. Host mode
// is not recoverable from the json alone (Dockerless was never persisted), so
// the on-disk mode marker supplies it; that path only ever runs for pre-runtime
// files and disappears on the next init.
func normalizeRuntimeForLoad(config *InitConfig, dockerlessMarker bool) {
	if config.Runtime == "" {
		config.Runtime = runtimeFromLegacy(config.WithDocker, dockerlessMarker)
	}
	config.WithDocker = runtimeWithDocker(config.Runtime)
	config.Dockerless = runtimeDockerless(config.Runtime)
}

// runtimeOrDefault is the runtime this config describes, tolerating a config
// built in code that never went through save/load normalization (the
// interactive path, and tests). The legacy booleans are inputs here and
// nowhere else -- read them through the accessors below, never directly.
func (c InitConfig) runtimeOrDefault() string {
	if c.Runtime == "" {
		return runtimeFromLegacy(c.WithDocker, c.Dockerless)
	}
	return c.Runtime
}

// withDockerSocket reports whether the workspace container gets the host
// docker socket mounted into it.
func (c InitConfig) withDockerSocket() bool {
	return runtimeWithDocker(c.runtimeOrDefault())
}

// isHostRuntime reports whether this project runs host-native, with no
// containers at all.
func (c InitConfig) isHostRuntime() bool {
	return runtimeDockerless(c.runtimeOrDefault())
}

// deriveAliasFromURL extracts owner/repo from a git URL
// e.g., "https://github.com/choonkeat/slash-commands.git" -> "choonkeat/slash-commands"
func deriveAliasFromURL(url string) (string, error) {
	if url == "" {
		return "", fmt.Errorf("empty URL")
	}

	// Remove .git suffix if present
	url = strings.TrimSuffix(url, ".git")

	// Find the last two path segments (owner/repo)
	// Works for: https://github.com/owner/repo, git@github.com:owner/repo, etc.
	parts := strings.Split(url, "/")
	if len(parts) < 2 {
		return "", fmt.Errorf("invalid git URL: cannot extract owner/repo from %q", url)
	}

	owner := parts[len(parts)-2]
	repo := parts[len(parts)-1]

	// Handle git@host:owner/repo format (owner might have : prefix)
	if strings.Contains(owner, ":") {
		ownerParts := strings.Split(owner, ":")
		owner = ownerParts[len(ownerParts)-1]
	}

	if owner == "" || repo == "" {
		return "", fmt.Errorf("invalid git URL: cannot extract owner/repo from %q", url)
	}

	return owner + "/" + repo, nil
}

// parseSlashCommandsEntry parses a single "[alias@]<git-url>" entry
func parseSlashCommandsEntry(entry string) (SlashCommandsRepo, error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return SlashCommandsRepo{}, fmt.Errorf("empty entry")
	}

	// Check for alias@url format
	// Only split on first @ to handle URLs that might contain @
	atIndex := strings.Index(entry, "@")
	if atIndex > 0 && !strings.HasPrefix(entry, "http") && !strings.HasPrefix(entry, "git@") {
		// Has alias prefix (e.g., "ck@https://...")
		alias := entry[:atIndex]
		url := entry[atIndex+1:]
		if url == "" {
			return SlashCommandsRepo{}, fmt.Errorf("empty URL after alias in %q", entry)
		}
		if alias == "swe-swe" {
			return SlashCommandsRepo{}, fmt.Errorf("alias %q is reserved for bundled slash commands", alias)
		}
		return SlashCommandsRepo{Alias: alias, URL: url}, nil
	}

	// No alias, derive from URL
	alias, err := deriveAliasFromURL(entry)
	if err != nil {
		return SlashCommandsRepo{}, err
	}
	return SlashCommandsRepo{Alias: alias, URL: entry}, nil
}

// parseSlashCommandsFlag parses the full --with-slash-commands flag value
// Format: "[alias@]<git-url> [alias@]<git-url> ..."
func parseSlashCommandsFlag(flag string) ([]SlashCommandsRepo, error) {
	flag = strings.TrimSpace(flag)
	if flag == "" {
		return nil, nil
	}

	// Split on whitespace
	entries := strings.Fields(flag)
	var repos []SlashCommandsRepo

	for _, entry := range entries {
		repo, err := parseSlashCommandsEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid slash commands entry %q: %v", entry, err)
		}
		repos = append(repos, repo)
	}

	return repos, nil
}

// parseSkillsEntry parses a single "[alias@]<git-url>" entry for --with-skills.
// Mirrors parseSlashCommandsEntry; "swe-swe" remains reserved so future
// bundled skills can take that namespace.
func parseSkillsEntry(entry string) (SkillsRepo, error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return SkillsRepo{}, fmt.Errorf("empty entry")
	}

	atIndex := strings.Index(entry, "@")
	if atIndex > 0 && !strings.HasPrefix(entry, "http") && !strings.HasPrefix(entry, "git@") {
		alias := entry[:atIndex]
		url := entry[atIndex+1:]
		if url == "" {
			return SkillsRepo{}, fmt.Errorf("empty URL after alias in %q", entry)
		}
		if alias == "swe-swe" {
			return SkillsRepo{}, fmt.Errorf("alias %q is reserved for bundled skills", alias)
		}
		return SkillsRepo{Alias: alias, URL: url}, nil
	}

	alias, err := deriveAliasFromURL(entry)
	if err != nil {
		return SkillsRepo{}, err
	}
	return SkillsRepo{Alias: alias, URL: entry}, nil
}

// parseSkillsFlag parses the full --with-skills flag value.
// Format: "[alias@]<git-url> [alias@]<git-url> ..."
func parseSkillsFlag(flag string) ([]SkillsRepo, error) {
	flag = strings.TrimSpace(flag)
	if flag == "" {
		return nil, nil
	}

	entries := strings.Fields(flag)
	var repos []SkillsRepo

	for _, entry := range entries {
		repo, err := parseSkillsEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid skills entry %q: %v", entry, err)
		}
		repos = append(repos, repo)
	}

	return repos, nil
}

// parseAgentList parses a comma-separated agent list and validates agent names
func parseAgentList(input string) ([]string, error) {
	if input == "" {
		return nil, nil
	}
	parts := strings.Split(input, ",")
	var agents []string
	for _, p := range parts {
		agent := strings.TrimSpace(strings.ToLower(p))
		if agent == "" {
			continue
		}
		valid := false
		for _, a := range allAgents {
			if agent == a {
				valid = true
				break
			}
		}
		if !valid {
			return nil, fmt.Errorf("unknown agent %q (available: %s)", agent, strings.Join(allAgents, ", "))
		}
		agents = append(agents, agent)
	}
	return agents, nil
}

// resolveAgents computes the final agent list based on --agents and --exclude-agents flags
func resolveAgents(agentsFlag, excludeFlag string) ([]string, error) {
	// Parse exclude list first
	excludeList, err := parseAgentList(excludeFlag)
	if err != nil {
		return nil, fmt.Errorf("--exclude-agents: %v", err)
	}
	excludeSet := make(map[string]bool)
	for _, e := range excludeList {
		excludeSet[e] = true
	}

	// If --agents is specified, use that list (minus excludes)
	if agentsFlag != "" {
		if agentsFlag == "all" {
			// Start with all agents, apply excludes
			var result []string
			for _, a := range allAgents {
				if !excludeSet[a] {
					result = append(result, a)
				}
			}
			return result, nil
		}
		agentList, err := parseAgentList(agentsFlag)
		if err != nil {
			return nil, fmt.Errorf("--agents: %v", err)
		}
		var result []string
		for _, a := range agentList {
			if !excludeSet[a] {
				result = append(result, a)
			}
		}
		return result, nil
	}

	// Default: all agents minus excludes
	var result []string
	for _, a := range allAgents {
		if !excludeSet[a] {
			result = append(result, a)
		}
	}
	return result, nil
}

// agentInList checks if an agent is in the list
func agentInList(agent string, list []string) bool {
	for _, a := range list {
		if a == agent {
			return true
		}
	}
	return false
}

func parsePreviewPortsRange(rangeStr string) ([]int, error) {
	trimmed := strings.TrimSpace(rangeStr)
	if trimmed == "" {
		return nil, fmt.Errorf("range is empty")
	}

	parts := strings.Split(trimmed, "-")
	if len(parts) < 1 || len(parts) > 2 {
		return nil, fmt.Errorf("invalid range format: %q", rangeStr)
	}

	startStr := strings.TrimSpace(parts[0])
	endStr := startStr
	if len(parts) == 2 {
		endStr = strings.TrimSpace(parts[1])
	}

	start, err := strconv.Atoi(startStr)
	if err != nil {
		return nil, fmt.Errorf("invalid start port %q", startStr)
	}
	end, err := strconv.Atoi(endStr)
	if err != nil {
		return nil, fmt.Errorf("invalid end port %q", endStr)
	}
	if start > end {
		return nil, fmt.Errorf("range start %d is greater than end %d", start, end)
	}
	if start < 3000 || end > 3999 {
		return nil, fmt.Errorf("range must be within 3000-3999 (got %d-%d)", start, end)
	}

	ports := make([]int, 0, end-start+1)
	for port := start; port <= end; port++ {
		ports = append(ports, port)
	}

	return ports, nil
}

func parsePublicPortsRange(rangeStr string) ([]int, error) {
	trimmed := strings.TrimSpace(rangeStr)
	if trimmed == "" {
		return nil, fmt.Errorf("range is empty")
	}

	parts := strings.Split(trimmed, "-")
	if len(parts) < 1 || len(parts) > 2 {
		return nil, fmt.Errorf("invalid range format: %q", rangeStr)
	}

	startStr := strings.TrimSpace(parts[0])
	endStr := startStr
	if len(parts) == 2 {
		endStr = strings.TrimSpace(parts[1])
	}

	start, err := strconv.Atoi(startStr)
	if err != nil {
		return nil, fmt.Errorf("invalid start port %q", startStr)
	}
	end, err := strconv.Atoi(endStr)
	if err != nil {
		return nil, fmt.Errorf("invalid end port %q", endStr)
	}
	if start > end {
		return nil, fmt.Errorf("range start %d is greater than end %d", start, end)
	}
	if start < 5000 || end > 5999 {
		return nil, fmt.Errorf("range must be within 5000-5999 (got %d-%d)", start, end)
	}

	ports := make([]int, 0, end-start+1)
	for port := start; port <= end; port++ {
		ports = append(ports, port)
	}

	return ports, nil
}

// parseSSLFlagValue parses the --ssl flag value into mode, host, domain components.
// Valid values: 'no', 'selfsign', 'selfsign@hostname', 'letsencrypt@domain', 'letsencrypt-staging@domain'
func parseSSLFlagValue(ssl string) (mode, host, domain string, err error) {
	mode = ssl
	if strings.HasPrefix(ssl, "selfsign@") {
		mode = "selfsign"
		host = strings.TrimPrefix(ssl, "selfsign@")
	} else if strings.HasPrefix(ssl, "letsencrypt-staging@") {
		mode = "letsencrypt-staging"
		domain = strings.TrimPrefix(ssl, "letsencrypt-staging@")
	} else if strings.HasPrefix(ssl, "letsencrypt@") {
		mode = "letsencrypt"
		domain = strings.TrimPrefix(ssl, "letsencrypt@")
	}
	if mode != "no" && mode != "selfsign" && mode != "letsencrypt" && mode != "letsencrypt-staging" {
		return "", "", "", fmt.Errorf("--ssl must be 'no', 'selfsign', 'selfsign@<hostname>', 'letsencrypt@<domain>', or 'letsencrypt-staging@<domain>', got %q", ssl)
	}
	return mode, host, domain, nil
}

func handleInit() {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	path := fs.String("project-directory", ".", "Project directory to initialize")
	agentsFlag := fs.String("agents", "", "Comma-separated list of agents to include (claude,gemini,codex,aider,goose,opencode,pi) or 'all'")
	excludeFlag := fs.String("exclude-agents", "", "Comma-separated list of agents to exclude")
	aptPackages := fs.String("apt-get-install", "", "Additional packages to install via apt-get (comma-separated)")
	npmPackages := fs.String("npm-install", "", "Additional packages to install via npm (comma-separated)")
	withDocker := fs.Bool("with-docker", false, "Mount Docker socket to allow container to run Docker commands on host")
	dockerless := fs.Bool("dockerless", false, "Initialize a host-native setup with no Docker (dumps the embedded binaries + wiring into .swe-swe; Linux, or macOS experimentally)")
	runtimeFlag := fs.String("runtime", DefaultRuntime, "Where the environment runs: 'container' (docker compose), 'container-with-docker-socket' (compose plus the host docker socket), or 'host' (no containers; Linux, or macOS experimentally)")
	withoutMCP := fs.Bool("without-mcp", false, "MCP-less mode (--runtime=host only): write no agent MCP config; swe-swe-server runs one mcp-cli-proxy per MCP server per session and the agent reaches every tool through the bundled mcp CLI over unix sockets. For hosts where the agent's native MCP client is gated.")
	withMCPApps := fs.Bool("with-mcp-apps", false, "Opt in to MCP Apps (tool pages shown in chat): swe-swe tells MCP servers it can show pages, so servers that hide pages from plain clients send them. Tools still return their plain text. Takes effect with --without-mcp only, for now.")
	// Note: dockerfile-only mode is auto-detected (no SSL + no tunnel = dockerfile-only)
	slashCommands := fs.String("with-slash-commands", "", "Git repos to clone as slash commands (space-separated, format: [alias@]<git-url>)")
	skills := fs.String("with-skills", "", "Git repos to clone as skills (space-separated, format: [alias@]<git-url>)")
	sslFlag := fs.String("ssl", "no", "SSL mode: 'no', 'selfsign', 'selfsign@hostname', 'letsencrypt@domain', 'letsencrypt-staging@domain'")
	emailFlag := fs.String("email", "", "Email for Let's Encrypt certificate expiry notifications (required for letsencrypt)")
	copyHomePathsFlag := fs.String("copy-home-paths", "", "Comma-separated paths relative to $HOME to copy into container home")
	reposDir := fs.String("repos-dir", "", "Host directory to mount at /repos for external repo clones (default: .swe-swe/repos in project)")
	terminalFontSize := fs.Int("terminal-font-size", 14, "Terminal font size in pixels")
	terminalFontFamily := fs.String("terminal-font-family", `Menlo, Monaco, "Courier New", monospace`, "Terminal font family")
	statusBarFontSize := fs.Int("status-bar-font-size", 12, "Status bar font size in pixels")
	statusBarFontFamily := fs.String("status-bar-font-family", "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif", "Status bar font family")
	previewPorts := fs.String("preview-ports", "3000-3019", "App preview port range (e.g., 3000-3019)")
	publicPorts := fs.String("public-ports", "5000-5019", "Public (no-auth) port range (e.g., 5000-5019)")
	proxyPortOffset := fs.Int("proxy-port-offset", 20000, "Offset added to app ports for proxy ports (e.g., port 3000 -> 23000 with offset 20000)")
	tunnelServerURL := fs.String("tunnel-server-url", "",
		"Tunnel server URL (e.g. https://tunnel.example.com). When set, the "+
			"generated docker-compose drops Traefik / Let's Encrypt / per-port "+
			"entrypoints; swe-swe-server binds 127.0.0.1 only and supervises "+
			"the swe-swe-tunnel client subprocess for inbound traffic. Empty "+
			"keeps the legacy Traefik-fronted compose.")
	tunnelUnique := fs.String("tunnel-unique", "",
		"Bare unique label for the tunnel registration (public hostname: "+
			"<unique>-tunnel.<server-suffix>). Only meaningful with "+
			"--tunnel-server-url. Baked into the generated compose as the "+
			"default for SWE_TUNNEL_UNIQUE; a runtime SWE_TUNNEL_UNIQUE env "+
			"var still overrides it, so existing env-based setups keep "+
			"working. Empty leaves the compose relying on the runtime env "+
			"var alone (the tunnel refuses to start if it ends up empty).")
	tunnelClientCert := fs.String("tunnel-client-cert", "",
		"Path to a PEM-encoded mTLS client certificate to present to the "+
			"tunnel server. Only meaningful with --tunnel-server-url. The "+
			"cert is staged inside the project so the generated compose "+
			"can mount it into the container at a fixed path. Empty leaves "+
			"the tunnel client without a cert (works against a daemon that "+
			"has not enabled --mtls-ca).")
	tunnelLocalPorts := fs.Bool("tunnel-local-ports", false,
		"Only meaningful with --tunnel-server-url. Tunnel mode normally "+
			"publishes no host ports (the swe-swe-server binds 127.0.0.1 "+
			"inside the container and is reachable only via the tunnel). "+
			"With this flag the generated compose widens the server bind to "+
			"all interfaces and publishes SWE_PORT plus the preview / "+
			"agent-chat / vnc / public port ranges on the host's 127.0.0.1, "+
			"so the machine running 'swe-swe up' can reach the containers "+
			"directly (e.g. curl localhost:1977). Host-loopback only; no "+
			"network exposure beyond the tunnel.")
	singlePort := fs.Bool("single-port", false,
		"This box is reachable on SWE_PORT and nothing else. The generated "+
			"compose publishes only that port -- no preview / agent-chat / "+
			"vnc / files / public ranges -- and defaults SWE_SINGLE_PORT=1, "+
			"so swe-swe-server binds no per-session proxy listeners and "+
			"serves every pane from the one listener at /proxy/{uuid}/... "+
			"with no reachability probe. Nothing is lost but the separate "+
			"no-login address for your app, which is a second address by "+
			"definition. Cannot be combined with --tunnel-server-url, which "+
			"reaches the panes through those very ports.")
	previousInitFlags := fs.String("previous-init-flags", "", "How to handle existing init config: 'reuse' or 'ignore'")
	askFlag := fs.String("ask", "", "Interactive init; optional value overrides metadata directory")
	metadataDirFlag := fs.String("metadata-dir", "", "Override metadata directory (default: auto-derived in ~/.swe-swe/projects/)")
	fs.Usage = func() { printInitFlagUsage(fs, os.Stderr) }
	fs.Parse(os.Args[2:])

	runtimeSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "runtime" {
			runtimeSet = true
		}
	})

	// Validate the runtime flags against each other up front, before any
	// filesystem work. A saved runtime from a previous init is folded in
	// later, once init.json has been read.
	if _, err := resolveRuntime(*runtimeFlag, runtimeSet, *withDocker, *dockerless, ""); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}

	// Validate --previous-init-flags
	if *previousInitFlags != "" && *previousInitFlags != "reuse" && *previousInitFlags != "ignore" {
		fmt.Fprintf(os.Stderr, "Error: --previous-init-flags must be 'reuse' or 'ignore', got %q\n", *previousInitFlags)
		os.Exit(1)
	}

	// Handle --ask flag: interactive init mode bypasses all other flag processing
	askProvided := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "ask" {
			askProvided = true
		}
	})
	if askProvided {
		*path = expandTilde(*path)
		absPath, err := filepath.Abs(*path)
		if err != nil {
			log.Fatalf("Failed to resolve path: %v", err)
		}
		if err := os.MkdirAll(absPath, 0755); err != nil {
			log.Fatalf("Failed to create directory %q: %v", absPath, err)
		}
		handleInteractiveInit(absPath, *askFlag)
		return
	}

	// Validate --ssl flag
	sslMode, sslHost, sslDomain, sslErr := parseSSLFlagValue(*sslFlag)
	if sslErr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", sslErr)
		os.Exit(1)
	}

	// Validate letsencrypt requirements
	if sslMode == "letsencrypt" || sslMode == "letsencrypt-staging" {
		if sslDomain == "" {
			fmt.Fprintf(os.Stderr, "Error: --ssl=%s requires a domain (e.g., --ssl=%s@example.com)\n", sslMode, sslMode)
			os.Exit(1)
		}
		if *emailFlag == "" {
			fmt.Fprintf(os.Stderr, "Error: --email is required when using Let's Encrypt (for certificate expiry notifications)\n")
			os.Exit(1)
		}
		// Validate domain resolves
		if _, err := net.LookupHost(sslDomain); err != nil {
			fmt.Fprintf(os.Stderr, "Error: domain %q does not resolve: %v\n", sslDomain, err)
			fmt.Fprintf(os.Stderr, "  Make sure your domain's DNS is configured before using Let's Encrypt.\n")
			os.Exit(1)
		}
	}

	// Parse and validate --copy-home-paths flag
	var copyHomePaths []string
	if *copyHomePathsFlag != "" {
		parts := strings.Split(*copyHomePathsFlag, ",")
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if strings.HasPrefix(p, "/") {
				fmt.Fprintf(os.Stderr, "Error: --copy-home-paths paths must be relative to $HOME, got absolute path %q\n", p)
				os.Exit(1)
			}
			if strings.Contains(p, "..") {
				fmt.Fprintf(os.Stderr, "Error: --copy-home-paths paths cannot contain '..', got %q\n", p)
				os.Exit(1)
			}
			copyHomePaths = append(copyHomePaths, p)
		}
	}

	// Collect explicitly-set flags for reuse patching
	explicitFlags := make(map[string]bool)
	if *previousInitFlags == "reuse" {
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "project-directory" && f.Name != "previous-init-flags" {
				explicitFlags[f.Name] = true
			}
		})
	}

	// Validate --proxy-port-offset
	if *proxyPortOffset < 1024 {
		fmt.Fprintf(os.Stderr, "Error: --proxy-port-offset must be >= 1024, got %d\n", *proxyPortOffset)
		os.Exit(1)
	}
	// 9019 is the highest real port that gets the offset applied: the top of
	// the files band (preview 3000-3019 + 6000 = 9000-9019). Keep this in sync
	// with the highest derived band so a large offset cannot push a proxy port
	// past 65535.
	if *proxyPortOffset+9019 >= 65536 {
		fmt.Fprintf(os.Stderr, "Error: --proxy-port-offset %d is too large (offset + max port must be < 65536)\n", *proxyPortOffset)
		os.Exit(1)
	}

	if *path == "" {
		*path = "."
	}

	// Expand ~ in path
	*path = expandTilde(*path)

	// Resolve agent list
	agents, err := resolveAgents(*agentsFlag, *excludeFlag)
	if err != nil {
		log.Fatalf("Failed to resolve agents: %v", err)
	}

	// Normalize apt packages (replace commas with spaces for apt-get)
	aptPkgs := strings.ReplaceAll(*aptPackages, ",", " ")
	aptPkgs = strings.TrimSpace(aptPkgs)

	// Normalize npm packages (replace commas with spaces for npm install)
	npmPkgs := strings.ReplaceAll(*npmPackages, ",", " ")
	npmPkgs = strings.TrimSpace(npmPkgs)

	// Parse slash commands flag early (may be overridden by --previous-init-flags=reuse)
	var slashCmds []SlashCommandsRepo
	if *slashCommands != "" {
		var err error
		slashCmds, err = parseSlashCommandsFlag(*slashCommands)
		if err != nil {
			log.Fatalf("Invalid --with-slash-commands value: %v", err)
		}
	}

	// Parse skills flag early (may be overridden by --previous-init-flags=reuse)
	var skillRepos []SkillsRepo
	if *skills != "" {
		var err error
		skillRepos, err = parseSkillsFlag(*skills)
		if err != nil {
			log.Fatalf("Invalid --with-skills value: %v", err)
		}
	}

	// Create directory if it doesn't exist
	absPath, err := filepath.Abs(*path)
	if err != nil {
		log.Fatalf("Failed to resolve path: %v", err)
	}

	if err := os.MkdirAll(absPath, 0755); err != nil {
		log.Fatalf("Failed to create directory %q: %v", absPath, err)
	}

	// Get metadata directory -- use flag override or auto-derive
	var sweDir string
	if *metadataDirFlag != "" {
		sweDir, err = filepath.Abs(*metadataDirFlag)
		if err != nil {
			log.Fatalf("Failed to resolve metadata dir: %v", err)
		}
	} else {
		sweDir, err = getMetadataDir(absPath)
		if err != nil {
			log.Fatalf("Failed to compute metadata directory: %v", err)
		}
	}

	// Check if project is already initialized (init.json exists)
	initConfigPath := filepath.Join(sweDir, "init.json")
	initConfigExists := false
	if _, err := os.Stat(initConfigPath); err == nil {
		initConfigExists = true
		// Project already initialized
		if *previousInitFlags == "" {
			fmt.Fprintf(os.Stderr, "Error: Project already initialized at %s\n\n", absPath)
			fmt.Fprintf(os.Stderr, "  To reapply saved configuration:\n")
			fmt.Fprintf(os.Stderr, "    swe-swe init --previous-init-flags=reuse\n\n")
			fmt.Fprintf(os.Stderr, "  To overwrite with new configuration:\n")
			fmt.Fprintf(os.Stderr, "    swe-swe init --previous-init-flags=ignore [options]\n")
			os.Exit(1)
		}
	}

	// Handle --previous-init-flags=reuse
	// Loads saved config as baseline, then patches with any explicitly-set flags.
	if *previousInitFlags == "reuse" {
		if !initConfigExists {
			fmt.Fprintf(os.Stderr, "Error: No saved configuration to reuse at %s\n\n", absPath)
			fmt.Fprintf(os.Stderr, "  Run init without --previous-init-flags first to create a configuration.\n")
			os.Exit(1)
		}
		// Load saved config as baseline
		savedConfig, err := loadInitConfig(sweDir)
		if err != nil {
			log.Fatalf("Failed to load saved config: %v", err)
		}
		// Start from saved values, then override with explicitly-set flags
		if !explicitFlags["agents"] && !explicitFlags["exclude-agents"] {
			agents = savedConfig.Agents
		}
		if !explicitFlags["apt-get-install"] {
			aptPkgs = savedConfig.AptPackages
		}
		if !explicitFlags["npm-install"] {
			npmPkgs = savedConfig.NpmPackages
		}
		// Restore the runtime mode as a unit. Deriving both legacy booleans
		// from it is what makes reuse round-trip a dockerless project: the
		// Dockerless field is not persisted to init.json, so before --runtime
		// existed a reuse silently re-inited it as a container. loadInitConfig
		// guarantees savedConfig.Runtime is populated even for older files.
		if !explicitFlags["runtime"] && !explicitFlags["with-docker"] && !explicitFlags["dockerless"] {
			*withDocker = runtimeWithDocker(savedConfig.Runtime)
			*dockerless = runtimeDockerless(savedConfig.Runtime)
		}
		if !explicitFlags["with-slash-commands"] {
			slashCmds = savedConfig.SlashCommands
		}
		if !explicitFlags["with-skills"] {
			skillRepos = savedConfig.Skills
		}
		if !explicitFlags["ssl"] {
			*sslFlag = savedConfig.SSL
			if *sslFlag == "" {
				*sslFlag = "no" // Default for old configs without SSL field
			}
		}
		if !explicitFlags["email"] {
			*emailFlag = savedConfig.Email
		}
		if !explicitFlags["preview-ports"] {
			if savedConfig.PreviewPorts != "" {
				*previewPorts = savedConfig.PreviewPorts
			}
		}
		if !explicitFlags["public-ports"] {
			if savedConfig.PublicPorts != "" {
				*publicPorts = savedConfig.PublicPorts
			}
		}
		if !explicitFlags["copy-home-paths"] {
			copyHomePaths = savedConfig.CopyHomePaths
		}
		if !explicitFlags["repos-dir"] {
			*reposDir = savedConfig.ReposDir
		}
		if !explicitFlags["terminal-font-size"] && savedConfig.TerminalFontSize != 0 {
			*terminalFontSize = savedConfig.TerminalFontSize
		}
		if !explicitFlags["terminal-font-family"] && savedConfig.TerminalFontFamily != "" {
			*terminalFontFamily = savedConfig.TerminalFontFamily
		}
		if !explicitFlags["status-bar-font-size"] && savedConfig.StatusBarFontSize != 0 {
			*statusBarFontSize = savedConfig.StatusBarFontSize
		}
		if !explicitFlags["status-bar-font-family"] && savedConfig.StatusBarFontFamily != "" {
			*statusBarFontFamily = savedConfig.StatusBarFontFamily
		}
		if !explicitFlags["proxy-port-offset"] && savedConfig.ProxyPortOffset != 0 {
			*proxyPortOffset = savedConfig.ProxyPortOffset
		}
		if !explicitFlags["tunnel-server-url"] {
			*tunnelServerURL = savedConfig.TunnelServerURL
		}
		if !explicitFlags["tunnel-unique"] {
			*tunnelUnique = savedConfig.TunnelUnique
		}
		if !explicitFlags["tunnel-client-cert"] {
			*tunnelClientCert = savedConfig.TunnelClientCert
		}
		if !explicitFlags["tunnel-local-ports"] {
			*tunnelLocalPorts = savedConfig.TunnelLocalPorts
		}
		if !explicitFlags["single-port"] {
			*singlePort = savedConfig.SinglePort
		}
		if !explicitFlags["without-mcp"] {
			*withoutMCP = savedConfig.WithoutMCP
		}
		if !explicitFlags["with-mcp-apps"] {
			*withMCPApps = savedConfig.WithMCPApps
		}
		if len(explicitFlags) > 0 {
			fmt.Printf("Reusing saved configuration from %s (with overrides)\n", initConfigPath)
		} else {
			fmt.Printf("Reusing saved configuration from %s\n", initConfigPath)
		}
	}

	// Fold the flags and any restored saved mode into one runtime, then
	// project it back onto the legacy booleans the rest of init.go still
	// dispatches on.
	resolvedRuntime, runtimeErr := resolveRuntime(*runtimeFlag, runtimeSet, *withDocker, *dockerless, "")
	if runtimeErr != nil {
		fmt.Fprintln(os.Stderr, "Error:", runtimeErr)
		os.Exit(1)
	}
	*withDocker = runtimeWithDocker(resolvedRuntime)
	*dockerless = runtimeDockerless(resolvedRuntime)

	// MCP-less is wired for the host runtime only: the container entrypoint
	// always writes the agent's native MCP config and never exports
	// SWE_MCP_LESS, so accepting the flag there would silently do nothing.
	if *withoutMCP && !*dockerless {
		fmt.Fprintf(os.Stderr, "Error: --without-mcp requires --runtime=host (got --runtime=%s)\n", resolvedRuntime)
		os.Exit(1)
	}

	// --with-mcp-apps is wired only through the MCP-less proxy fleet so far
	// (native MCP waits on agent-chat `wrap`). Keep the setting -- it takes
	// effect on a later --without-mcp re-init and stays forward-compatible --
	// but say plainly that it does nothing yet.
	if *withMCPApps && !*withoutMCP {
		fmt.Fprintln(os.Stderr, "Note: --with-mcp-apps takes effect only with --without-mcp for now; saved, but this setup will not advertise MCP Apps support")
	}

	// Single-port mode and tunnel mode contradict each other: tunneld reaches
	// every pane by dialing this box's per-session proxy listeners, and
	// --single-port is the instruction not to open them. swe-swe-server
	// refuses the same pair at boot; refusing it here means the operator finds
	// out before a project is generated around it.
	if *singlePort && *tunnelServerURL != "" {
		fmt.Fprintln(os.Stderr, "Error: --single-port cannot be combined with --tunnel-server-url: the tunnel reaches every pane through this box's per-session proxy ports, and --single-port is the instruction not to open them. Drop one of the two")
		os.Exit(1)
	}

	// Host runtime is host-native: refuse early on an unsupported CLI platform
	// before writing anything, since the embedded binaries are not portable.
	if *dockerless {
		if err := dockerlessGOOSGuard(runtime.GOOS); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
	}

	// Build config from parsed flag values
	config := InitConfig{
		Agents:      agents,
		AptPackages: aptPkgs,
		NpmPackages: npmPkgs,
		WithDocker:  *withDocker,
		Dockerless:  *dockerless,
		Runtime:     resolvedRuntime,
		WithoutMCP:  *withoutMCP,
		WithMCPApps: *withMCPApps,
		// Tunnel mode forces the full compose template path (not the
		// dockerfile-only shim) so the {{IF TUNNEL}} / {{IF NO_TUNNEL}}
		// branches in docker-compose.yml take effect: drop traefik:
		// service, drop per-port labels, add SWE_TUNNEL_SERVER_URL env.
		DockerfileOnly:      *sslFlag == "no" && *tunnelServerURL == "",
		SlashCommands:       slashCmds,
		Skills:              skillRepos,
		SSL:                 *sslFlag,
		Email:               *emailFlag,
		PreviewPorts:        *previewPorts,
		PublicPorts:         *publicPorts,
		CopyHomePaths:       copyHomePaths,
		ReposDir:            *reposDir,
		TerminalFontSize:    *terminalFontSize,
		TerminalFontFamily:  *terminalFontFamily,
		StatusBarFontSize:   *statusBarFontSize,
		StatusBarFontFamily: *statusBarFontFamily,
		ProxyPortOffset:     *proxyPortOffset,
		TunnelServerURL:     *tunnelServerURL,
		TunnelUnique:        *tunnelUnique,
		TunnelClientCert:    *tunnelClientCert,
		TunnelLocalPorts:    *tunnelLocalPorts,
		SinglePort:          *singlePort,
	}

	// Re-parse SSL from config.SSL in case reuse overwrote sslFlag
	if *previousInitFlags == "reuse" {
		sslMode, sslHost, sslDomain, sslErr = parseSSLFlagValue(config.SSL)
		if sslErr != nil {
			log.Fatalf("Invalid SSL value in saved config: %v", sslErr)
		}
	}

	if config.isHostRuntime() {
		executeDockerlessInit(absPath, sweDir, config)
		return
	}

	executeInit(absPath, sweDir, config, sslMode, sslHost, sslDomain)
}

// executeInit performs the actual project initialization: creates directories,
// processes templates, writes files, and saves the configuration.
// sweDir is the metadata directory (e.g. ~/.swe-swe/projects/<hash>/).
func executeInit(absPath string, sweDir string, config InitConfig, sslMode, sslHost, sslDomain string) {
	previewPortsRange, err := parsePreviewPortsRange(config.PreviewPorts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: --preview-ports must be in the form start-end within 3000-3999 (e.g., 3000-3019). %v\n", err)
		os.Exit(1)
	}

	// Derive agent chat port range from preview ports (+1000)
	agentChatPortsRange := make([]int, len(previewPortsRange))
	for i, p := range previewPortsRange {
		agentChatPortsRange[i] = agentChatPort(p)
	}

	publicPortsRange, err := parsePublicPortsRange(config.PublicPorts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: --public-ports must be in the form start-end within 5000-5999 (e.g., 5000-5019). %v\n", err)
		os.Exit(1)
	}

	if err := os.MkdirAll(sweDir, 0755); err != nil {
		log.Fatalf("Failed to create metadata directory: %v", err)
	}

	// A prior `init --dockerless` leaves a mode marker that `swe-swe up`
	// checks before anything else; clear it so this docker-mode init
	// actually takes effect.
	if err := clearDockerlessMarker(sweDir); err != nil {
		log.Fatalf("Failed to clear dockerless marker: %v", err)
	}

	// Capture host user's UID and GID for container app user creation
	hostUID := os.Getuid()
	hostGID := os.Getgid()
	config.HostUID = hostUID
	config.HostGID = hostGID
	fmt.Printf("Detected host user: UID=%d GID=%d\n", hostUID, hostGID)

	// Create bin, home, and certs subdirectories in sweDir (project config directory)
	binDir := filepath.Join(sweDir, "bin")
	homeDir := filepath.Join(sweDir, "home")
	certsDir := filepath.Join(sweDir, "certs")
	for _, dir := range []string{binDir, homeDir, certsDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			log.Fatalf("Failed to create directory %q: %v", dir, err)
		}
	}

	// Create worktrees directory in workspace (absPath/.swe-swe/worktrees)
	// This is where docker-compose.yml mounts from: ${WORKSPACE_DIR:-.}/.swe-swe/worktrees
	workspaceSweDir := filepath.Join(absPath, ".swe-swe")
	worktreesDir := filepath.Join(workspaceSweDir, "worktrees")
	if err := os.MkdirAll(worktreesDir, 0755); err != nil {
		log.Fatalf("Failed to create directory %q: %v", worktreesDir, err)
	}

	// Create repos directory only when --repos-dir is NOT specified
	// (when user specifies --repos-dir, they are responsible for the directory)
	// This is in workspace: ${WORKSPACE_DIR:-.}/.swe-swe/repos
	if config.ReposDir == "" {
		reposDirPath := filepath.Join(workspaceSweDir, "repos")
		if err := os.MkdirAll(reposDirPath, 0755); err != nil {
			log.Fatalf("Failed to create directory %q: %v", reposDirPath, err)
		}
	}

	// Set home directory ownership to UID 1000 (the container's app user)
	// recursively. This is needed when running as root on Linux, otherwise
	// the app user cannot write to its home directory. Errors are ignored
	// because this only works when running as root on Linux.
	filepath.Walk(homeDir, func(path string, info os.FileInfo, err error) error {
		if err == nil {
			os.Chown(path, 1000, 1000)
		}
		return nil
	})

	// Copy paths from user's $HOME to project home directory
	if len(config.CopyHomePaths) > 0 {
		userHome, err := os.UserHomeDir()
		if err != nil {
			log.Fatalf("Failed to get user home directory: %v", err)
		}
		for _, relPath := range config.CopyHomePaths {
			srcPath := filepath.Join(userHome, relPath)
			destPath := filepath.Join(homeDir, relPath)

			// Check if source exists
			srcInfo, err := os.Stat(srcPath)
			if os.IsNotExist(err) {
				fmt.Printf("Warning: %s does not exist, skipping\n", srcPath)
				continue
			}
			if err != nil {
				fmt.Printf("Warning: cannot access %s: %v, skipping\n", srcPath, err)
				continue
			}

			// Create parent directories at destination
			if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
				log.Fatalf("Failed to create parent directories for %s: %v", destPath, err)
			}

			// Copy the file or directory
			if srcInfo.IsDir() {
				if err := copyDir(srcPath, destPath); err != nil {
					log.Fatalf("Failed to copy directory %s to %s: %v", srcPath, destPath, err)
				}
			} else {
				if err := copyFile(srcPath, destPath); err != nil {
					log.Fatalf("Failed to copy file %s to %s: %v", srcPath, destPath, err)
				}
			}
			fmt.Printf("Copied %s -> %s\n", srcPath, destPath)

			// Set ownership to UID 1000 for the copied files
			filepath.Walk(destPath, func(path string, info os.FileInfo, err error) error {
				if err == nil {
					os.Chown(path, 1000, 1000)
				}
				return nil
			})
		}

		// If a ~/.ssh/config was copied (either directly or as part of a
		// .ssh directory copy), neutralise macOS-only keywords so OpenSSH
		// on Linux does not abort the whole config. Without this, git over
		// SSH fails with "Bad configuration option: usekeychain" on every
		// container that copied a Mac ssh_config in.
		sshConfigPath := filepath.Join(homeDir, ".ssh", "config")
		if err := ensureSSHConfigPortable(sshConfigPath); err != nil {
			fmt.Printf("Warning: could not sanitize %s for Linux: %v\n", sshConfigPath, err)
		}
	}

	// Write bundled slash commands once to a swe-swe-owned canonical store,
	// then project them into each agent-specific directory.
	if err := installBundledSlashCommands(homeDir); err != nil {
		log.Fatalf("Failed to install bundled slash commands: %v", err)
	}

	// Write .path file to record the project path
	pathFile := filepath.Join(sweDir, ".path")
	if err := os.WriteFile(pathFile, []byte(absPath), 0644); err != nil {
		log.Fatalf("Failed to write path file: %v", err)
	}

	// Generate project name from directory name for multi-project isolation
	projectName := sanitizeProjectName(filepath.Base(absPath))

	// Handle enterprise certificates and write .env file (always includes PROJECT_NAME)
	// This allows the certificate detection to inform the Dockerfile template
	hasCerts := handleCertificatesAndEnv(sweDir, certsDir, projectName)

	// Append preview and agent chat port ranges to .env so swe-swe-server uses the correct ranges
	if len(previewPortsRange) > 0 {
		envFilePath := filepath.Join(sweDir, ".env")
		f, err := os.OpenFile(envFilePath, os.O_APPEND|os.O_WRONLY, 0644)
		if err == nil {
			fmt.Fprintf(f, "SWE_PREVIEW_PORTS=%d-%d\n", previewPortsRange[0], previewPortsRange[len(previewPortsRange)-1])
			fmt.Fprintf(f, "SWE_AGENT_CHAT_PORTS=%d-%d\n", agentChatPortsRange[0], agentChatPortsRange[len(agentChatPortsRange)-1])
			fmt.Fprintf(f, "SWE_PUBLIC_PORTS=%d-%d\n", publicPortsRange[0], publicPortsRange[len(publicPortsRange)-1])
			fmt.Fprintf(f, "SWE_PROXY_PORT_OFFSET=%d\n", config.ProxyPortOffset)
			f.Close()
		}
	}

	// Generate self-signed certificate if SSL mode is selfsign
	// Certs are stored in shared location ~/.swe-swe/tls/ so users only need to trust once
	if sslMode == "selfsign" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			log.Fatalf("Failed to get user home directory: %v", err)
		}
		tlsDir := filepath.Join(userHome, ".swe-swe", "tls")
		if err := os.MkdirAll(tlsDir, 0755); err != nil {
			log.Fatalf("Failed to create TLS directory: %v", err)
		}
		// Check if certificate already exists
		certPath := filepath.Join(tlsDir, "server.crt")
		if _, err := os.Stat(certPath); os.IsNotExist(err) {
			if err := generateSelfSignedCert(tlsDir, sslHost); err != nil {
				log.Fatalf("Failed to generate self-signed certificate: %v", err)
			}
			if sslHost != "" {
				fmt.Printf("Generated self-signed SSL certificate for %s in %s\n", sslHost, tlsDir)
			} else {
				fmt.Printf("Generated self-signed SSL certificate in %s\n", tlsDir)
			}
		} else {
			fmt.Printf("Reusing existing SSL certificate from %s\n", tlsDir)
		}
	}

	// Create ACME directory for Let's Encrypt certificate storage
	if sslMode == "letsencrypt" || sslMode == "letsencrypt-staging" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			log.Fatalf("Failed to get user home directory: %v", err)
		}
		acmeDir := filepath.Join(userHome, ".swe-swe", "acme")
		if err := os.MkdirAll(acmeDir, 0755); err != nil {
			log.Fatalf("Failed to create ACME directory: %v", err)
		}
		// Create empty acme.json if it doesn't exist (Traefik requires proper permissions)
		acmeFile := filepath.Join(acmeDir, "acme.json")
		if _, err := os.Stat(acmeFile); os.IsNotExist(err) {
			if err := os.WriteFile(acmeFile, []byte("{}"), 0600); err != nil {
				log.Fatalf("Failed to create ACME storage file: %v", err)
			}
		}
		modeStr := "production"
		if sslMode == "letsencrypt-staging" {
			modeStr = "staging (internal testing)"
		}
		fmt.Printf("Let's Encrypt SSL enabled for %s (%s)\n", sslDomain, modeStr)
		fmt.Printf("ACME storage: %s\n", acmeDir)
	}

	// The dumped swe-swe-server/ tree is a pure, regenerated Docker build
	// context: every file comes from templates/host/swe-swe-server/, and the
	// build compiles it in-container (COPY swe-swe-server/*.go ./; go build)
	// without ever writing back. `init` otherwise only *writes* templates and
	// never reconciles deletions, so a renamed/removed template (e.g.
	// tailscale.go -> listen.go) would orphan a stale file that the `*.go` glob
	// then compiles -- a redeclaration build break. Wipe the tree first so it is
	// always an exact mirror of the templates, immune to any future rename or
	// delete. Same principle already applied to container-templates below.
	serverBuildDir := filepath.Join(sweDir, "swe-swe-server")
	if err := os.RemoveAll(serverBuildDir); err != nil {
		log.Fatalf("Failed to clean swe-swe-server directory: %v", err)
	}

	// Extract embedded files
	// Files that go to metadata directory (~/.swe-swe/projects/<path>/)
	// Walk embedded templates/host/ to discover all files automatically.
	// New files are included by default -- no whitelist to maintain.
	var hostFiles []string
	if err := iofs.WalkDir(assets, "templates/host", func(path string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		// Skip test files -- not needed in production builds
		if strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		hostFiles = append(hostFiles, path)
		return nil
	}); err != nil {
		log.Fatalf("Failed to walk templates/host: %v", err)
	}

	// Files that go to project directory (accessible by Claude in container)
	containerFiles := []string{
		"templates/container/.swe-swe/docs/AGENTS.md",
		"templates/container/.swe-swe/docs/browser-automation.md",
	}

	if config.withDockerSocket() {
		containerFiles = append(containerFiles, "templates/container/.swe-swe/docs/docker.md")
	}

	// Always include app-preview.md since split-pane UI is always available
	containerFiles = append(containerFiles, "templates/container/.swe-swe/docs/app-preview.md")

	// Always include multi-service.md: the Procfile runner (swe-run) is the
	// docker-free multi-service path and is available in every session.
	containerFiles = append(containerFiles, "templates/container/.swe-swe/docs/multi-service.md")

	// Print selected agents
	if len(config.Agents) > 0 {
		fmt.Printf("Selected agents: %s\n", strings.Join(config.Agents, ", "))
	} else {
		fmt.Println("No agents selected (minimal environment)")
	}
	if config.AptPackages != "" {
		fmt.Printf("Additional apt packages: %s\n", config.AptPackages)
	}
	if config.NpmPackages != "" {
		fmt.Printf("Additional npm packages: %s\n", config.NpmPackages)
	}
	if config.withDockerSocket() {
		fmt.Println("Docker access: enabled (container can run Docker commands on host)")
	}

	// Print slash commands info
	for _, repo := range config.SlashCommands {
		fmt.Printf("Slash commands: %s -> /tmp/slash-commands/%s\n", repo.URL, repo.Alias)
	}

	// Which per-session ports the generated files PUBLISH (compose port
	// mappings, Traefik entrypoints and routes). Single-port mode publishes
	// none: the box is reachable on SWE_PORT and nothing else, and
	// swe-swe-server binds no per-session proxy listener to forward to.
	// The container-internal ranges are untouched -- they still name the real
	// preview / agent-chat / VNC / files servers, which do run.
	publishedPreviewPorts, publishedPublicPorts := previewPortsRange, publicPortsRange
	if config.SinglePort {
		publishedPreviewPorts, publishedPublicPorts = nil, nil
	}

	for _, hostFile := range hostFiles {
		content, err := assets.ReadFile(hostFile)
		if err != nil {
			log.Fatalf("Failed to read embedded file %q: %v", hostFile, err)
		}

		// Auth is now embedded in swe-swe-server -- skip standalone auth service files
		if strings.HasPrefix(hostFile, "templates/host/auth/") {
			continue
		}

		// Skip Pi mcp-bridge extension when pi isn't a selected agent.
		// (Dockerfile only COPYs it under {{IF PI}}, so leaving it in the build
		// context with pi disabled would be dead weight and a confusing artifact.)
		if hostFile == "templates/host/mcp-bridge.ts" && !agentInList("pi", config.Agents) {
			continue
		}

		// Skip compose-only files when dockerfile-only mode is enabled
		// (docker-compose.yml is NOT skipped -- a minimal shim is generated instead)
		if config.DockerfileOnly {
			if hostFile == "templates/host/traefik-dynamic.yml" ||
				hostFile == "templates/host/.dockerignore" {
				continue
			}
		}

		// Process Dockerfile template with conditional sections
		if hostFile == "templates/host/Dockerfile" {
			content = []byte(processDockerfileTemplate(string(content), config.Agents, config.AptPackages, config.NpmPackages, config.withDockerSocket(), hasCerts, config.SlashCommands, config.Skills, hostUID, hostGID, config.TunnelServerURL))
			// In dockerfile-only mode, add EXPOSE and ENV defaults so the
			// platform sees the port without needing a separate .env file.
			// (The CMD itself already uses ${SWE_PORT:-1977} from the template.)
			if config.DockerfileOnly {
				contentStr := string(content)
				contentStr = strings.Replace(contentStr,
					"# Default command: run swe-swe-server",
					"# Environment variables for dockerfile-only mode\nENV SWE_PORT=1977\nENV SWE_SWE_PASSWORD=changeme\n\nEXPOSE ${SWE_PORT:-1977}\n\n# Default command: run swe-swe-server",
					1)
				content = []byte(contentStr)
			}
		}

		// Process docker-compose.yml template with conditional sections
		if hostFile == "templates/host/docker-compose.yml" {
			if config.DockerfileOnly {
				// Generate minimal compose shim for dockerfile-only mode
				// Conditional sections match the full compose template's swe-swe service
				certVolume := ""
				certEnvVars := ""
				if hasCerts {
					certVolume = "\n      - ./certs:/swe-swe/certs:ro"
					certEnvVars = "\n      - NODE_EXTRA_CA_CERTS=${NODE_EXTRA_CA_CERTS:-}\n      - SSL_CERT_FILE=${SSL_CERT_FILE:-}"
				}
				reposDirValue := config.ReposDir
				if reposDirValue == "" {
					reposDirValue = "${WORKSPACE_DIR:-.}/.swe-swe/repos"
				}
				dockerVolume := ""
				if config.withDockerSocket() {
					dockerVolume = "\n      - /var/run/docker.sock:/var/run/docker.sock"
				}
				// Build port mappings for browser-accessible proxy ports.
				// Single-port mode publishes none of them: the box is
				// reachable on SWE_PORT and nothing else, so forwarding 100
				// host ports to listeners the server will not even bind is
				// pure noise -- and a forwarded port ACCEPTS a connection
				// before discovering nothing is behind it, which is exactly
				// what the mode exists to avoid.
				var extraPorts string
				if len(previewPortsRange) > 0 && !config.SinglePort {
					ppo := config.ProxyPortOffset
					firstPreview := previewPortsRange[0]
					lastPreview := previewPortsRange[len(previewPortsRange)-1]
					firstAC := agentChatPortsRange[0]
					lastAC := agentChatPortsRange[len(agentChatPortsRange)-1]
					firstVNC := vncPort(firstPreview)
					lastVNC := vncPort(lastPreview)
					firstFiles := filesPort(firstPreview)
					lastFiles := filesPort(lastPreview)
					extraPorts += fmt.Sprintf("\n      - \"%d-%d:%d-%d\"", previewProxyPort(firstPreview, ppo), previewProxyPort(lastPreview, ppo), previewProxyPort(firstPreview, ppo), previewProxyPort(lastPreview, ppo))
					extraPorts += fmt.Sprintf("\n      - \"%d-%d:%d-%d\"", agentChatProxyPort(firstAC, ppo), agentChatProxyPort(lastAC, ppo), agentChatProxyPort(firstAC, ppo), agentChatProxyPort(lastAC, ppo))
					// Publish the auth-checked proxy listener, NOT the raw
					// upstream: container-side vncProxyPort/filesProxyPort are
					// where requireAuthCookie lives, while firstVNC/firstFiles
					// are x11vnc and md-serve speaking to nobody in particular.
					// Mapping the proxy port to the raw port (as this did) both
					// served the workspace with no password check and left the
					// browser's reachability probe unanswered, so the Files pane
					// could never use its port form. Mirrors the preview and
					// agent-chat lines above.
					extraPorts += fmt.Sprintf("\n      - \"%d-%d:%d-%d\"", vncProxyPort(firstVNC, ppo), vncProxyPort(lastVNC, ppo), vncProxyPort(firstVNC, ppo), vncProxyPort(lastVNC, ppo))
					extraPorts += fmt.Sprintf("\n      - \"%d-%d:%d-%d\"", filesProxyPort(firstFiles, ppo), filesProxyPort(lastFiles, ppo), filesProxyPort(firstFiles, ppo), filesProxyPort(lastFiles, ppo))
				}
				if len(publicPortsRange) > 0 && !config.SinglePort {
					firstPub := publicPortsRange[0]
					lastPub := publicPortsRange[len(publicPortsRange)-1]
					extraPorts += fmt.Sprintf("\n      - \"%d-%d:%d-%d\"", firstPub, lastPub, firstPub, lastPub)
				}
				// `swe-swe init --single-port` bakes the setting in as the
				// default, so `swe-swe up` needs no environment at all; an
				// explicit SWE_SINGLE_PORT= in the shell still wins.
				singlePortDefault := ""
				if config.SinglePort {
					singlePortDefault = "1"
				}
				content = []byte(fmt.Sprintf(`services:
  swe-swe:
    build:
      context: .
      dockerfile: Dockerfile
    extra_hosts:
      - "host.docker.internal:host-gateway"
    ports:
      - "${SWE_PORT:-1977}:${SWE_PORT:-1977}"%s
    volumes:
      - ${WORKSPACE_DIR:-.}:/workspace
      - ${WORKSPACE_DIR:-.}/.swe-swe/worktrees:/worktrees
      - %s:/repos
      - ./home:/home/app%s%s
      # Global-tier 'swe-swe proxy --global' scripts (host home, shared across projects)
      - ${HOME}/.swe-swe/proxy:/home/app/.swe-swe/proxy
      # File uploads: Docker-managed volume on disk (see docker-compose.yml)
      - uploads:/workspace/.swe-swe/uploads
    working_dir: /workspace
    environment:
      - SWE_PORT=${SWE_PORT:-1977}
      - SWE_SWE_PASSWORD=${SWE_SWE_PASSWORD:-changeme}
      - ANTHROPIC_API_KEY=${ANTHROPIC_API_KEY:-}
      - SWE_PREVIEW_PORTS=${SWE_PREVIEW_PORTS:-3000-3019}
      - SWE_AGENT_CHAT_PORTS=${SWE_AGENT_CHAT_PORTS:-4000-4019}
      - SWE_PUBLIC_PORTS=${SWE_PUBLIC_PORTS:-5000-5019}
      # Wildcard host-demux: serve every per-port pane as {port}.{this
      # hostname} on the ONE published port, so a box whose *.domain DNS
      # points at it needs no tunnel. Empty = off (the default).
      - SWE_PUBLIC_HOSTNAME=${SWE_PUBLIC_HOSTNAME:-}
      # One reachable port and nothing else: bind no per-session proxy ports,
      # advertise none, and serve every pane from this one listener with no
      # reachability probe. Empty = off (the default). swe-swe init
      # --single-port publishes no extra ports above and defaults this to 1;
      # without it the ranges above are still forwarded by docker, and setting
      # this only stops anything inside the container from listening on them.
      - SWE_SINGLE_PORT=${SWE_SINGLE_PORT:-%s}
      - SWE_CDP_PORTS=${SWE_CDP_PORTS:-6000-6019}
      - SWE_VNC_PORTS=${SWE_VNC_PORTS:-7000-7019}
      - PORT=${PORT:-}%s
    restart: unless-stopped

volumes:
  uploads:
`, extraPorts, reposDirValue, certVolume, dockerVolume, singlePortDefault, certEnvVars))
			} else {
				content = []byte(processSimpleTemplate(string(content), config.withDockerSocket(), config.SSL, hostUID, hostGID, config.Email, sslDomain, config.ReposDir, publishedPreviewPorts, publishedPublicPorts, config.ProxyPortOffset, config.TunnelServerURL, config.TunnelUnique, config.TunnelClientCert, config.TunnelLocalPorts))
			}
		}

		// Process traefik-dynamic.yml template with SSL conditional sections
		if hostFile == "templates/host/traefik-dynamic.yml" {
			content = []byte(processSimpleTemplate(string(content), config.withDockerSocket(), config.SSL, hostUID, hostGID, config.Email, sslDomain, config.ReposDir, publishedPreviewPorts, publishedPublicPorts, config.ProxyPortOffset, config.TunnelServerURL, config.TunnelUnique, config.TunnelClientCert, config.TunnelLocalPorts))
		}

		// Process entrypoint.sh template with conditional sections
		if hostFile == "templates/host/entrypoint.sh" {
			content = []byte(processEntrypointTemplate(string(content), config.Agents, config.withDockerSocket(), config.SlashCommands, config.Skills))
		}

		// Inject version info and proxy port offset into swe-swe-server main.go
		if hostFile == "templates/host/swe-swe-server/main.go" {
			contentStr := string(content)
			contentStr = strings.Replace(contentStr, `Version   = "dev"`, fmt.Sprintf(`Version   = "%s"`, Version), 1)
			contentStr = strings.Replace(contentStr, `GitCommit = "unknown"`, fmt.Sprintf(`GitCommit = "%s"`, GitCommit), 1)
			contentStr = strings.Replace(contentStr, "proxyPortOffset    = 20000", fmt.Sprintf("proxyPortOffset    = %d", config.ProxyPortOffset), 1)
			content = []byte(contentStr)
		}

		// Process terminal-ui.js template with UI customization values
		if hostFile == "templates/host/swe-swe-server/static/terminal-ui.js" {
			content = []byte(processTerminalUITemplate(string(content), config.StatusBarFontSize, config.StatusBarFontFamily, config.TerminalFontSize, config.TerminalFontFamily))
		}

		// Process the stylesheets with UI customization values
		if hostFile == "templates/host/swe-swe-server/static/styles/terminal-ui.css" ||
			hostFile == "templates/host/swe-swe-server/static/styles/settings-panel.css" {
			content = []byte(processTerminalUITemplate(string(content), config.StatusBarFontSize, config.StatusBarFontFamily, config.TerminalFontSize, config.TerminalFontFamily))
		}

		// Calculate destination path, preserving subdirectories
		relPath := strings.TrimPrefix(hostFile, "templates/host/")
		// Rename go.mod.txt and go.sum.txt back to go.mod/go.sum
		// (workaround for go:embed excluding directories with go.mod files)
		if strings.HasSuffix(relPath, "go.mod.txt") || strings.HasSuffix(relPath, "go.sum.txt") {
			relPath = strings.TrimSuffix(relPath, ".txt")
		}
		destPath := filepath.Join(sweDir, relPath)

		// Create parent directories if needed
		destDir := filepath.Dir(destPath)
		if err := os.MkdirAll(destDir, os.FileMode(0755)); err != nil {
			log.Fatalf("Failed to create directory %q: %v", destDir, err)
		}

		// entrypoint.sh should be executable
		fileMode := os.FileMode(0644)
		if filepath.Base(hostFile) == "entrypoint.sh" {
			fileMode = os.FileMode(0755)
		}

		if err := os.WriteFile(destPath, content, fileMode); err != nil {
			log.Fatalf("Failed to write %q: %v", destPath, err)
		}
		fmt.Printf("Created %s\n", destPath)
	}

	// Extract container files (go to project directory, accessible by Claude)
	for _, containerFile := range containerFiles {
		content, err := assets.ReadFile(containerFile)
		if err != nil {
			log.Fatalf("Failed to read embedded file %q: %v", containerFile, err)
		}

		// Calculate destination path in project directory
		relPath := strings.TrimPrefix(containerFile, "templates/container/")
		destPath := filepath.Join(absPath, relPath)

		// Create parent directories if needed
		destDir := filepath.Dir(destPath)
		if err := os.MkdirAll(destDir, os.FileMode(0755)); err != nil {
			log.Fatalf("Failed to create directory %q: %v", destDir, err)
		}

		if err := os.WriteFile(destPath, content, 0644); err != nil {
			log.Fatalf("Failed to write %q: %v", destPath, err)
		}
		fmt.Printf("Created %s\n", destPath)

		// Also write baseline snapshot for three-way merge during updates
		// Baseline always uses the template content (not merged)
		baselinePath := filepath.Join(absPath, ".swe-swe", "baseline", relPath)
		baselineDir := filepath.Dir(baselinePath)
		if err := os.MkdirAll(baselineDir, os.FileMode(0755)); err != nil {
			log.Fatalf("Failed to create baseline directory %q: %v", baselineDir, err)
		}
		if err := os.WriteFile(baselinePath, content, 0644); err != nil {
			log.Fatalf("Failed to write baseline %q: %v", baselinePath, err)
		}
	}

	// Copy ALL container templates into server source for embedding in server binary.
	// This allows the server to write swe-swe files into cloned repos and new projects.
	// All files are included unconditionally (extra docs cause no harm).
	// Clean the directory first so stale files from previous inits don't leak into the Docker image.
	containerTemplatesDir := filepath.Join(sweDir, "swe-swe-server", "container-templates")
	if err := os.RemoveAll(containerTemplatesDir); err != nil {
		log.Fatalf("Failed to clean container-templates directory: %v", err)
	}
	// Auth is now embedded in swe-swe-server -- remove stale standalone auth directory from previous inits
	authDir := filepath.Join(sweDir, "auth")
	if err := os.RemoveAll(authDir); err != nil {
		log.Fatalf("Failed to clean auth directory: %v", err)
	}
	allContainerTemplates := []string{
		"templates/container/.swe-swe/docs/AGENTS.md",
		"templates/container/.swe-swe/docs/browser-automation.md",
		"templates/container/.swe-swe/docs/app-preview.md",
		"templates/container/.swe-swe/docs/multi-service.md",
	}
	if config.withDockerSocket() {
		allContainerTemplates = append(allContainerTemplates, "templates/container/.swe-swe/docs/docker.md")
	}
	for _, tmplFile := range allContainerTemplates {
		content, err := assets.ReadFile(tmplFile)
		if err != nil {
			log.Fatalf("Failed to read embedded file %q: %v", tmplFile, err)
		}
		relPath := strings.TrimPrefix(tmplFile, "templates/container/")
		destPath := filepath.Join(sweDir, "swe-swe-server", "container-templates", relPath)
		destDir := filepath.Dir(destPath)
		if err := os.MkdirAll(destDir, os.FileMode(0755)); err != nil {
			log.Fatalf("Failed to create directory %q: %v", destDir, err)
		}
		if err := os.WriteFile(destPath, content, 0644); err != nil {
			log.Fatalf("Failed to write %q: %v", destPath, err)
		}
		fmt.Printf("Created %s\n", destPath)
	}

	// Save init configuration for --previous-init-flags=reuse
	if err := saveInitConfig(sweDir, config); err != nil {
		log.Fatalf("Failed to save init config: %v", err)
	}

	fmt.Printf("\nInitialized swe-swe project at %s\n", absPath)
	fmt.Printf("View all projects: swe-swe list\n")
	fmt.Printf("Next: cd %s && swe-swe up\n", absPath)
}
