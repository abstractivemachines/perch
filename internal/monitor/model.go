package monitor

import "time"

// Snapshot contains local observations, not a transaction across repositories.
type Snapshot struct {
	watchAccountConfig bool // Runtime dependency; never serialized into inventory caches.
	identityWarning    string
	identityInfo       Identity
	discoveryWarnings  map[string][]string
	SchemaVersion      int          `json:"schema_version"`
	StartedAt          time.Time    `json:"started_at"`
	ObservedAt         time.Time    `json:"observed_at"`
	Complete           bool         `json:"complete"`
	Cached             bool         `json:"cached"`
	Repositories       []Repository `json:"repositories"`
	Warnings           []string     `json:"warnings"`
}

type Repository struct {
	InventoryOnly bool          `json:"inventory_only,omitempty"`
	Ownership     Ownership     `json:"ownership"`
	Path          string        `json:"path"`
	CommonDir     string        `json:"common_dir"`
	Branches      []Branch      `json:"branches"`
	Worktrees     []Worktree    `json:"worktrees"`
	Errors        []string      `json:"errors"`
	Config        []ConfigEntry `json:"config"`
}

type Branch struct {
	Name        string `json:"name"`
	Ref         string `json:"ref"`
	Head        string `json:"head"`
	Upstream    string `json:"upstream"`
	Tracking    string `json:"tracking"`
	CommittedAt string `json:"committed_at"`
	Subject     string `json:"subject"`
}

type Worktree struct {
	Kind        string        `json:"kind"` // main, linked, or bare; from Git's worktree inventory
	Path        string        `json:"path"`
	Branch      string        `json:"branch"`
	Head        string        `json:"head"`
	UpdatedAt   time.Time     `json:"updated_at,omitempty"`
	Detached    bool          `json:"detached"`
	Bare        bool          `json:"bare"`
	Locked      bool          `json:"locked"`
	LockReason  string        `json:"lock_reason"`
	Prunable    bool          `json:"prunable"`
	PruneReason string        `json:"prune_reason"`
	Missing     bool          `json:"missing"`
	Operation   string        `json:"operation"`
	Status      *Status       `json:"status"`
	Error       string        `json:"error"`
	Config      []ConfigEntry `json:"config"`
}

type Status struct {
	Staged    int      `json:"staged"`
	Unstaged  int      `json:"unstaged"`
	Untracked int      `json:"untracked"`
	Conflicts int      `json:"conflicts"`
	Changes   []Change `json:"changes"`
	// ignored lists paths matching the worktree's Git ignore rules, relative
	// to it, for source watching. It is not part of the JSON output.
	ignored []string
	// noCommits is set when the branch has no commits yet. It is not part of
	// the JSON output; there, a worktree head of all zeros means the same.
	noCommits bool
}

type Change struct {
	Path     string `json:"path"`
	Original string `json:"original,omitempty"`
	Index    string `json:"index"`
	Worktree string `json:"worktree"`
	Kind     string `json:"kind"`
}

func (s Status) Dirty() bool {
	return s.Staged+s.Unstaged+s.Untracked+s.Conflicts > 0
}

func (w Worktree) State() string {
	switch {
	case w.Missing:
		return "missing"
	case w.Bare:
		return "bare"
	case w.Error != "" || w.Status == nil:
		return "unknown"
	case w.Status.Conflicts > 0:
		return "conflict"
	case w.Operation != "":
		return w.Operation
	case w.Status.noCommits:
		// Every file is new until the first commit, so "changed" could not tell
		// an untouched repository from one in use.
		return "no commits"
	case w.Status.Dirty():
		return "changed"
	default:
		return "clean"
	}
}
