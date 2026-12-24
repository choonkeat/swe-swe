package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Working pairs (tasks/2026-12-25-homepage-assistant-button.md): the repo +
// agent combinations in which an agent has replied in chat at least once, in
// the repo's main workspace. Only these can become the homepage's Assistant.
//
// Saved in a file of their own because recordings are deleted after a while.

type assistantPair struct {
	Repo      string    `json:"repo"`  // main workspace folder
	Agent     string    `json:"agent"` // AssistantConfig.Binary
	LastReply time.Time `json:"last_reply"`
}

type assistantPairStore struct {
	mu     sync.Mutex
	loaded bool
	pairs  []assistantPair
	// read is how far each chat event log has been searched for replies.
	read map[string]int64
}

var assistantPairs = &assistantPairStore{}

func assistantPairsPath() string {
	return filepath.Join(sweHomeDir, "homepage-assistant", "pairs.json")
}

// mainWorkspaces is every folder that counts as a repo's main workspace.
func mainWorkspaces() map[string]bool {
	dirs := map[string]bool{workspaceDir: true}
	for _, r := range localRepos() {
		dirs[r.Path] = true
	}
	return dirs
}

// load reads the file. Without one it starts from the recordings still here.
// Callers hold mu.
func (st *assistantPairStore) load() {
	if st.loaded {
		return
	}
	st.loaded = true
	st.read = map[string]int64{}
	data, err := os.ReadFile(assistantPairsPath())
	if err == nil {
		if err = json.Unmarshal(data, &st.pairs); err == nil {
			return
		}
	}
	if !errors.Is(err, fs.ErrNotExist) {
		log.Printf("Homepage assistant: %s unusable, rebuilding it from recordings: %v", assistantPairsPath(), err)
	}
	st.pairs = pairsFromRecordings()
	st.save()
}

func (st *assistantPairStore) save() {
	path := assistantPairsPath()
	data, err := json.MarshalIndent(st.pairs, "", "  ")
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = atomicWriteFile(path, append(data, '\n'), 0o644)
		}
	}
	if err != nil {
		log.Printf("Homepage assistant: could not save %s: %v", path, err)
	}
}

// noteLive looks for new agent replies in the running sessions' chats.
func (st *assistantPairStore) noteLive() {
	type source struct{ dir, agent, log string }
	var sources []source
	sessionsMu.RLock()
	for _, s := range sessions {
		if s.SessionMode == "chat" && s.ParentUUID == "" && s.ChatLogPath != "" {
			sources = append(sources, source{s.WorkDir, s.Assistant, s.ChatLogPath})
		}
	}
	sessionsMu.RUnlock()

	if len(sources) == 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.load()
	mains := mainWorkspaces()
	changed := false
	for _, src := range sources {
		if src.dir == "" {
			src.dir = workspaceDir
		}
		if !mains[src.dir] {
			continue
		}
		replied, read := agentReplied(src.log, st.read[src.log])
		st.read[src.log] = read
		if !replied {
			continue
		}
		at := time.Now()
		if fi, err := os.Stat(src.log); err == nil {
			at = fi.ModTime()
		}
		st.pairs = withReply(st.pairs, assistantPair{src.dir, src.agent, at})
		changed = true
	}
	if changed {
		st.save()
	}
}

// usable lists the pairs that can be started now, most recent reply first: the
// repo is still on this machine and the agent still installed.
func (st *assistantPairStore) usable() []assistantPair {
	st.noteLive()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.load()
	mains := mainWorkspaces()
	list := []assistantPair{}
	for _, p := range st.pairs {
		if mains[p.Repo] && homepageAgentName(p.Agent) != "" {
			list = append(list, p)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].LastReply.After(list[j].LastReply) })
	return list
}

func withReply(pairs []assistantPair, p assistantPair) []assistantPair {
	for i := range pairs {
		if pairs[i].Repo == p.Repo && pairs[i].Agent == p.Agent {
			if p.LastReply.After(pairs[i].LastReply) {
				pairs[i].LastReply = p.LastReply
			}
			return pairs
		}
	}
	return append(pairs, p)
}

// homepageAgentName is an installed homepage agent's display name, or "".
func homepageAgentName(binary string) string {
	for _, a := range availableAssistants {
		if a.Homepage && a.Binary == binary {
			return a.Name
		}
	}
	return ""
}

// agentReplied reports whether a chat event log holds a reply at or after
// offset, and how far it read. A line still being written is left for later.
// Progress updates do not count: they are sent before the work succeeds.
func agentReplied(path string, offset int64) (bool, int64) {
	f, err := os.Open(path)
	if err != nil {
		return false, offset
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || fi.Size() == offset {
		return false, offset
	} else if fi.Size() < offset {
		offset = 0 // replaced by a shorter one
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return false, offset
	}
	replied := false
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return replied, offset
		}
		offset += int64(len(line))
		if replied {
			continue
		}
		var ev struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &ev) == nil {
			replied = ev.Type == "agentMessage" || ev.Type == "verbalReply" || ev.Type == "draw"
		}
	}
}

// pairsFromRecordings finds the pairs in the recordings on disk. Newest first,
// so each pair costs one chat log and not all of them.
func pairsFromRecordings() []assistantPair {
	paths, _ := filepath.Glob(filepath.Join(recordingsDir, "session-*.metadata.json"))
	var metas []RecordingMetadata
	mains := mainWorkspaces()
	for _, path := range paths {
		stem := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "session-"), ".metadata.json")
		if _, child, ok := parseRecordingFilename(stem); !ok || child != "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var m RecordingMetadata
		if json.Unmarshal(data, &m) != nil || m.SessionMode != "chat" || m.AgentBinary == "" {
			continue
		}
		if m.WorkDir == "" {
			m.WorkDir = workspaceDir
		}
		if mains[m.WorkDir] {
			metas = append(metas, m)
		}
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].StartedAt.After(metas[j].StartedAt) })
	pairs := []assistantPair{}
	seen := map[[2]string]bool{}
	for _, m := range metas {
		key := [2]string{m.WorkDir, m.AgentBinary}
		if seen[key] {
			continue
		}
		events := findChatEventsFile(m.UUID)
		if events == "" {
			continue
		}
		if ok, _ := agentReplied(events, 0); !ok {
			continue
		}
		seen[key] = true
		at := m.StartedAt
		if m.EndedAt != nil {
			at = *m.EndedAt
		}
		pairs = append(pairs, assistantPair{m.WorkDir, m.AgentBinary, at})
	}
	return pairs
}

// pairChoice is one row of the homepage's repo / model box.
type pairChoice struct {
	Repo      string `json:"repo"`
	Agent     string `json:"agent"`
	AgentName string `json:"agentName"`
	RemoteURL string `json:"remoteURL"`
	DirName   string `json:"dirName"`
	Branch    string `json:"branch,omitempty"`
}

func assistantPairChoices() []pairChoice {
	names := map[string]string{}
	for _, r := range localRepos() {
		names[r.Path] = r.DirName
	}
	repos := map[string]pairChoice{} // git is asked once per repo
	list := []pairChoice{}
	for _, p := range assistantPairs.usable() {
		c, ok := repos[p.Repo]
		if !ok {
			c = pairChoice{Repo: p.Repo, DirName: names[p.Repo], Branch: checkedOutBranch(p.Repo)}
			if c.DirName == "" {
				c.DirName = filepath.Base(p.Repo)
			}
			if url, err := getRepoOriginURL(p.Repo); err == nil {
				c.RemoteURL = url
			}
			repos[p.Repo] = c
		}
		c.Agent, c.AgentName = p.Agent, homepageAgentName(p.Agent)
		list = append(list, c)
	}
	return list
}
