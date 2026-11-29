package resolver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sergpolozov/agentbridge/internal/model"
	"github.com/sergpolozov/agentbridge/internal/security"
	"github.com/sergpolozov/agentbridge/internal/storage"
)

// Resolver maps filesystem paths, symlinks, git roots, worktrees, and user aliases
// to a stable, isolated Project.
type Resolver struct {
	Store *storage.Store
}

// New creates a Resolver backed by store.
func New(store *storage.Store) *Resolver {
	return &Resolver{Store: store}
}

// Canonicalize resolves symlinks and cleans path.
func Canonicalize(path string) string {
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(path)
}

// GitInfo holds resolved git repository metadata for a directory.
type GitInfo struct {
	IsRepo    bool
	TopLevel  string
	CommonDir string
}

// DetectGit inspects dir using git rev-parse to find the repository root and
// common git directory (to link git worktrees back to the main repository).
func DetectGit(dir string) GitInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	topCmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel")
	topOut, err := topCmd.Output()
	if err != nil {
		return GitInfo{}
	}
	top := Canonicalize(strings.TrimSpace(string(topOut)))

	commonCmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	commonOut, err := commonCmd.Output()
	common := ""
	if err == nil {
		common = Canonicalize(strings.TrimSpace(string(commonOut)))
	}
	return GitInfo{
		IsRepo:    true,
		TopLevel:  top,
		CommonDir: common,
	}
}

// DeriveProjectID generates a deterministic, human-readable project ID from the
// canonical root path.
func DeriveProjectID(canonicalRoot string) string {
	base := strings.ToLower(filepath.Base(canonicalRoot))
	var slug strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			slug.WriteRune(r)
		} else if r == '-' || r == '_' || r == ' ' {
			slug.WriteByte('-')
		}
		if slug.Len() >= 24 {
			break
		}
	}
	s := strings.Trim(slug.String(), "-")
	if s == "" {
		s = "project"
	}
	sum := sha256.Sum256([]byte(canonicalRoot))
	return fmt.Sprintf("%s-%s", s, hex.EncodeToString(sum[:4]))
}

// ResolveExisting finds an already-registered project matching cwd via canonical path,
// git root, worktrees, or explicit aliases. It never merges projects by name or git remote alone.
func (r *Resolver) ResolveExisting(cwd string) (model.Project, bool, error) {
	canon := Canonicalize(cwd)
	git := DetectGit(canon)

	projects, err := r.Store.ListProjects()
	if err != nil {
		return model.Project{}, false, err
	}

	for _, p := range projects {
		if MatchesProject(p, canon, git) {
			if _, err := r.Store.RecoverProjectTransactions(p.ID); err != nil {
				return model.Project{}, false, fmt.Errorf("recover interrupted project updates: %w", err)
			}
			return p, true, nil
		}
	}
	return model.Project{}, false, nil
}

// ResolveOrInit resolves an existing project or initializes a new isolated project
// at the canonical root (Git top-level if inside a repo, otherwise canon).
func (r *Resolver) ResolveOrInit(cwd string) (model.Project, bool, error) {
	if existing, ok, err := r.ResolveExisting(cwd); err != nil {
		return model.Project{}, false, err
	} else if ok {
		return existing, false, nil
	}

	canon := Canonicalize(cwd)
	git := DetectGit(canon)
	root := canon
	if git.IsRepo && git.TopLevel != "" {
		root = git.TopLevel
	}
	proj := model.Project{
		ID:            DeriveProjectID(root),
		Name:          filepath.Base(root),
		CanonicalPath: root,
		GitRoot:       git.TopLevel,
	}
	if git.IsRepo && git.CommonDir != "" && filepath.Dir(git.CommonDir) != root {
		proj.Worktrees = []string{root}
	}
	created, err := r.Store.EnsureProjectLayout(proj)
	return created, true, err
}

// MatchesProject reports whether a workspace path (and its GitInfo) belongs to project p.
func MatchesProject(p model.Project, canonPath string, git GitInfo) bool {
	if canonPath == "" {
		return false
	}
	if sameOrSubpath(canonPath, p.CanonicalPath) {
		return true
	}
	if p.GitRoot != "" && git.IsRepo && git.TopLevel != "" {
		if Canonicalize(p.GitRoot) == Canonicalize(git.TopLevel) {
			return true
		}
	}
	if git.IsRepo && git.CommonDir != "" {
		projectGit := DetectGit(p.CanonicalPath)
		if projectGit.IsRepo && projectGit.CommonDir != "" && Canonicalize(projectGit.CommonDir) == Canonicalize(git.CommonDir) {
			return true
		}
	}
	for _, wt := range p.Worktrees {
		if sameOrSubpath(canonPath, Canonicalize(wt)) {
			return true
		}
	}
	for _, alias := range p.Aliases {
		if sameOrSubpath(canonPath, Canonicalize(alias)) {
			return true
		}
	}
	return false
}

// AddAlias registers an alternative path (e.g., after a move/rename or worktree)
// onto an existing project.
func (r *Resolver) AddAlias(projectID, aliasPath string) (model.Project, error) {
	p, err := r.Store.LoadProject(projectID)
	if err != nil {
		return p, err
	}
	canon := Canonicalize(aliasPath)
	for _, a := range p.Aliases {
		if Canonicalize(a) == canon {
			return p, nil
		}
	}
	p.Aliases = append(p.Aliases, canon)
	return r.Store.UpdateProject(p, p.Version)
}

func sameOrSubpath(target, root string) bool {
	if root == "" || target == "" {
		return false
	}
	target = Canonicalize(target)
	root = Canonicalize(root)
	if target == root {
		return true
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// GitSnapshot captures the current branch, HEAD SHA, dirty files, and recent commit.
func GitSnapshot(dir string) model.GitSnapshot {
	git := DetectGit(dir)
	if !git.IsRepo {
		return model.GitSnapshot{IsRepo: false}
	}
	snap := model.GitSnapshot{IsRepo: true}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
		snap.Branch = strings.TrimSpace(string(out))
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--short", "HEAD").Output(); err == nil {
		snap.HeadSHA = strings.TrimSpace(string(out))
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain").Output(); err == nil {
		for _, line := range bytes.Split(out, []byte{'\n'}) {
			s := strings.TrimSpace(string(line))
			if s != "" {
				snap.DirtyFiles = append(snap.DirtyFiles, s)
			}
			if len(snap.DirtyFiles) >= 25 {
				break
			}
		}
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", dir, "log", "-1", "--oneline").Output(); err == nil {
		snap.RecentCommit = strings.TrimSpace(string(out))
	}
	snap.WorkingTreeDigest = workingTreeDigest(ctx, dir)
	return snap
}

func workingTreeDigest(ctx context.Context, dir string) string {
	hash := sha256.New()
	for _, args := range [][]string{{"diff", "--binary"}, {"diff", "--cached", "--binary"}} {
		if out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output(); err == nil {
			_, _ = hash.Write(out)
		}
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "--others", "--exclude-standard", "-z").Output()
	if err == nil {
		for _, rel := range bytes.Split(out, []byte{0}) {
			name := string(rel)
			if name == "" || security.IsCredentialFile(name) || filepath.IsAbs(name) {
				continue
			}
			path := filepath.Join(dir, filepath.Clean(name))
			if !sameOrSubpath(Canonicalize(path), Canonicalize(dir)) {
				continue
			}
			_, _ = hash.Write([]byte(name))
			info, err := os.Lstat(path)
			if err != nil {
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				link, err := os.Readlink(path)
				if err == nil {
					_, _ = hash.Write([]byte(link))
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if info.Size() > 1<<20 {
				_, _ = fmt.Fprintf(hash, "%d:%d", info.Size(), info.ModTime().UnixNano())
				continue
			}
			file, err := os.Open(path)
			if err != nil {
				continue
			}
			_, _ = io.Copy(hash, file)
			_ = file.Close()
		}
	}
	return hex.EncodeToString(hash.Sum(nil)[:8])
}
