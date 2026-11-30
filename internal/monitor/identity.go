package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Identity struct {
	Host               string            `json:"host"`
	Login              string            `json:"login"`
	Emails             []string          `json:"emails"`
	Organizations      map[string]string `json:"organizations"`
	OrganizationsKnown bool              `json:"organizations_known"`
	ObservedAt         time.Time         `json:"observed_at"`
	Warning            string            `json:"warning,omitempty"`
}

type IdentityProvider struct {
	mu         sync.Mutex
	identity   Identity
	selection  string
	invalidate bool
}

// Invalidate makes the next Get ask GitHub again. It runs when gh's account
// files change, so cached repository permissions are dropped too.
func (p *IdentityProvider) Invalidate() {
	p.mu.Lock()
	p.invalidate = true
	p.mu.Unlock()
	invalidateRepositoryAccess()
}

func commandOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out := &boundedBuffer{limit: 1 << 20}
	cmd.Stdout = out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return out.Bytes(), nil
}

func (p *IdentityProvider) Get(ctx context.Context) Identity {
	p.mu.Lock()
	defer p.mu.Unlock()
	invalidate := p.invalidate
	p.invalidate = false
	host := os.Getenv("GH_HOST")
	if host == "" {
		host = "github.com"
	}
	host = strings.ToLower(host)
	loginBytes, _ := commandOutput(ctx, "gh", "config", "get", "user", "--host", host)
	configuredLogin := strings.TrimSpace(string(loginBytes))
	tokenOverride := githubTokenOverride()
	selection := fmt.Sprintf("%s/%s/%t", host, configuredLogin, tokenOverride)
	ttl := 15 * time.Minute
	if p.identity.Login == "" {
		ttl = time.Minute
	}
	if !invalidate && p.selection == selection && !p.identity.ObservedAt.IsZero() && time.Since(p.identity.ObservedAt) < ttl {
		return p.identity
	}
	p.selection = selection
	cacheBase, _ := cacheRoot()
	cachePath := filepath.Join(cacheBase, "perch", "identity.json")
	if !invalidate && configuredLogin != "" && !tokenOverride && cacheBase != "" {
		if bytes, err := readCacheFile(cachePath, 1<<20); err == nil {
			var cached Identity
			if json.Unmarshal(bytes, &cached) == nil && cached.Host == host && strings.EqualFold(cached.Login, configuredLogin) && time.Since(cached.ObservedAt) >= 0 && time.Since(cached.ObservedAt) < 15*time.Minute {
				p.identity = cached
				return cached
			}
		}
	}
	identity := Identity{Host: host, Emails: []string{}, Organizations: map[string]string{}, ObservedAt: time.Now().UTC()}
	if bytes, err := commandOutput(ctx, "git", "config", "--global", "--get", "user.email"); err == nil {
		identity.Emails = append(identity.Emails, strings.ToLower(strings.TrimSpace(string(bytes))))
	}
	data, err := commandOutput(ctx, "gh", "api", "--hostname", host, "user")
	var account struct {
		Login string
		ID    int64
		Email string
	}
	if err != nil || json.Unmarshal(data, &account) != nil || account.Login == "" {
		identity.Warning = "GitHub account could not be verified; remote ownership remains uncertain. Sign in with gh auth login."
		p.identity = identity
		return identity
	}
	identity.Login = account.Login
	if account.Email != "" {
		identity.Emails = append(identity.Emails, strings.ToLower(account.Email))
	}
	if host == "github.com" {
		identity.Emails = append(identity.Emails, strings.ToLower(account.Login)+"@users.noreply.github.com", fmt.Sprintf("%d+%s@users.noreply.github.com", account.ID, strings.ToLower(account.Login)))
	}
	data, err = commandOutput(ctx, "gh", "api", "--hostname", host, "--paginate", "user/memberships/orgs?state=active&per_page=100")
	if err == nil {
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		identity.OrganizationsKnown = true
		for {
			var memberships []struct {
				Role         string
				State        string
				Organization struct{ Login string }
			}
			err := decoder.Decode(&memberships)
			if err == io.EOF {
				break
			}
			if err != nil {
				identity.OrganizationsKnown = false
				break
			}
			for _, membership := range memberships {
				if membership.State == "active" {
					identity.Organizations[strings.ToLower(membership.Organization.Login)] = membership.Role
				}
			}
		}
	}
	if !identity.OrganizationsKnown {
		identity.Warning = "Organization roles unavailable; organization ownership may remain uncertain."
	}
	p.identity = identity
	if cacheBase != "" && !tokenOverride {
		_ = writePrivateJSON(cachePath, identity)
	}
	return identity
}

func githubConfigDirectory() string {
	if path := os.Getenv("GH_CONFIG_DIR"); path != "" {
		return path
	}
	if path := os.Getenv("XDG_CONFIG_HOME"); path != "" {
		return filepath.Join(path, "gh")
	}
	if runtime.GOOS == "windows" {
		if path := os.Getenv("AppData"); path != "" {
			return filepath.Join(path, "GitHub CLI")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gh")
}

func writePrivateJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".cache-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
